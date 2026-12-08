package store

import (
	"database/sql"
	"errors"

	"github.com/timjaanson/cubby/internal/access"
	"github.com/timjaanson/cubby/internal/apierr"
	"github.com/timjaanson/cubby/internal/auth"
	"github.com/timjaanson/cubby/internal/names"
)

// Creators are visitors who may create spaces where the server limits that
// (create = "creators"). Only the operator makes one: cubby admin creator,
// or an enrollment code from cubby admin enroll. Nothing inside a space
// depends on it.

// EnrollCode is an admin enrollment code, without its secret.
type EnrollCode struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
}

// ErrEnrollCode is every refused enrollment code: unknown, used or expired.
var ErrEnrollCode = &apierr.Error{Status: 404, Code: "enroll_code_invalid",
	Message: "This enrollment code doesn't work: it's wrong, used or expired. Ask the server's operator for a new one."}

// ErrNoVisitor is an admin command naming a visitor that doesn't exist.
func ErrNoVisitor(id string) error {
	return &apierr.Error{Status: 404, Code: "no_visitor", Message: "No visitor " + id + "."}
}

// CreateEnrollCode makes a one-use code that makes one visitor a creator.
// It returns the code once; only its hash is kept.
func (s *Store) CreateEnrollCode(label string, ttl int64) (EnrollCode, string, error) {
	now := NowMs()
	id, code := names.NewEnrollCodeID(), names.RandomToken("enr_")
	_, err := s.srv.Exec(`INSERT INTO enroll_codes (id, hash, label, created_at, expires) VALUES (?, ?, ?, ?, ?)`,
		id, names.HashSecret(code), label, now, now+ttl)
	return EnrollCode{ID: id, Label: label, Created: now, Expires: now + ttl}, code, err
}

// UseEnrollCode makes key's visitor a creator with an enrollment code, in
// one transaction: a new key becomes a new visitor, a known one keeps its
// visitor. A visitor that already is a creator leaves the code unused.
func (s *Store) UseEnrollCode(key *auth.Key, label, code string) (id string, created bool, err error) {
	tx, err := s.srv.Begin()
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	var since sql.NullInt64
	known := tx.QueryRow(`SELECT d.visitor, v.creator_since FROM devices d JOIN visitors v ON v.id = d.visitor WHERE d.id = ?`, key.ID).Scan(&id, &since) == nil
	if known && since.Valid {
		return id, false, nil
	}
	now := NowMs()
	var codeID, codeLabel string
	err = tx.QueryRow(`SELECT id, label FROM enroll_codes WHERE hash = ? AND used_at IS NULL AND expires > ?`, names.HashSecret(code), now).Scan(&codeID, &codeLabel)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrEnrollCode
	}
	if err != nil {
		return "", false, err
	}
	if !known {
		id = names.NewVisitorID()
		if _, err = tx.Exec(`INSERT INTO visitors (id, created_at, last_seen_at) VALUES (?, ?, ?)`, id, nowS(), nowS()); err != nil {
			return "", false, err
		}
		if err = insertDevice(tx, key, id, label, nil); err != nil {
			return "", false, err
		}
	}
	note := "code " + codeID
	if codeLabel != "" {
		note += " (" + codeLabel + ")"
	}
	if _, err = tx.Exec(`UPDATE visitors SET creator_since = ?, creator_note = ? WHERE id = ?`, now, note, id); err != nil {
		return "", false, err
	}
	if _, err = tx.Exec(`UPDATE enroll_codes SET used_at = ?, visitor = ? WHERE id = ?`, now, id, codeID); err != nil {
		return "", false, err
	}
	return id, !known, tx.Commit()
}

// SetCreator makes a visitor a creator with a note, or stops them being
// one. Their spaces stay as they are.
func (s *Store) SetCreator(id string, on bool, note string) error {
	var r sql.Result
	var err error
	if on {
		r, err = s.srv.Exec(`UPDATE visitors SET creator_since = coalesce(creator_since, ?), creator_note = ? WHERE id = ?`, NowMs(), note, id)
	} else {
		r, err = s.srv.Exec(`UPDATE visitors SET creator_since = NULL, creator_note = '' WHERE id = ?`, id)
	}
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoVisitor(id)
	}
	return nil
}

// IsCreator says whether a visitor may create spaces when the server
// limits that to creators.
func (s *Store) IsCreator(visitor string) bool {
	var since sql.NullInt64
	s.srv.QueryRow(`SELECT creator_since FROM visitors WHERE id = ?`, visitor).Scan(&since)
	return since.Valid
}

// VisitorRow is one visitor in cubby admin visitors.
type VisitorRow struct {
	ID           string `json:"id"`
	Creator      bool   `json:"creator"`
	CreatorSince int64  `json:"creatorSince,omitempty"` // ms
	CreatorNote  string `json:"creatorNote,omitempty"`
	Owns         int    `json:"owns"`    // spaces where they're an owner
	Devices      int    `json:"devices"` // signed-in devices
	Created      int64  `json:"created"` // s
	LastSeen     int64  `json:"lastSeen"`
}

// Visitors lists every visitor: creators first, then by last seen, newest
// first. Owns comes from each space's members, so it reads every space.
func (s *Store) Visitors() ([]VisitorRow, error) {
	owns, err := s.owners()
	if err != nil {
		return nil, err
	}
	rows, err := s.srv.Query(`SELECT v.id, v.creator_since, v.creator_note, v.created_at, v.last_seen_at,
		(SELECT count(*) FROM devices d WHERE d.visitor = v.id)
		FROM visitors v ORDER BY v.creator_since IS NULL, v.last_seen_at DESC, v.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VisitorRow{}
	for rows.Next() {
		var r VisitorRow
		var since sql.NullInt64
		if err := rows.Scan(&r.ID, &since, &r.CreatorNote, &r.Created, &r.LastSeen, &r.Devices); err != nil {
			return nil, err
		}
		r.Creator, r.CreatorSince, r.Owns = since.Valid, since.Int64, owns[r.ID]
		out = append(out, r)
	}
	return out, rows.Err()
}

// owners counts, per visitor, the spaces they own.
func (s *Store) owners() (map[string]int, error) {
	out := map[string]int{}
	for _, sp := range s.Spaces() {
		ms, err := s.Members(sp.Name, false)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if m.Access == access.Owner {
				out[m.ID]++
			}
		}
	}
	return out, nil
}

// pruneEnrollCodes drops codes a day past their end, used or not.
func (s *Store) pruneEnrollCodes() {
	s.srv.Exec(`DELETE FROM enroll_codes WHERE expires < ?`, NowMs()-24*3600*1000)
}
