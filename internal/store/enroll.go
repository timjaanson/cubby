package store

import (
	"database/sql"
	"errors"

	"github.com/timjaanson/cubby/internal/apierr"
	"github.com/timjaanson/cubby/internal/auth"
	"github.com/timjaanson/cubby/internal/names"
)

// How a visitor became a creator.
const (
	ViaInvite = "invite"
	ViaCode   = "code"
)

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
	var creator bool
	known := tx.QueryRow(`SELECT d.visitor, v.creator FROM devices d JOIN visitors v ON v.id = d.visitor WHERE d.id = ?`, key.ID).Scan(&id, &creator) == nil
	if known && creator {
		return id, false, nil
	}
	now := NowMs()
	var codeID string
	err = tx.QueryRow(`SELECT id FROM enroll_codes WHERE hash = ? AND used_at IS NULL AND expires > ?`, names.HashSecret(code), now).Scan(&codeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrEnrollCode
	}
	if err != nil {
		return "", false, err
	}
	if known {
		if _, err = tx.Exec(`UPDATE visitors SET creator = 1 WHERE id = ?`, id); err != nil {
			return "", false, err
		}
	} else {
		id = names.NewVisitorID()
		if _, err = tx.Exec(`INSERT INTO visitors (id, created_at, last_seen_at, creator) VALUES (?, ?, ?, 1)`, id, nowS(), nowS()); err != nil {
			return "", false, err
		}
		if err = insertDevice(tx, key, id, label, nil); err != nil {
			return "", false, err
		}
	}
	if _, err = tx.Exec(`UPDATE enroll_codes SET used_at = ?, visitor = ? WHERE id = ?`, now, id, codeID); err != nil {
		return "", false, err
	}
	if _, err = tx.Exec(`INSERT OR REPLACE INTO enrollments (visitor, via, code, created_at) VALUES (?, ?, ?, ?)`, id, ViaCode, codeID, now); err != nil {
		return "", false, err
	}
	return id, !known, tx.Commit()
}

// MakeCreator lets a visitor create spaces, because they redeemed an
// invite minted by by. The first way they became one is the one recorded.
func (s *Store) MakeCreator(visitor, by, space, invite string) error {
	if _, err := s.srv.Exec(`UPDATE visitors SET creator = 1 WHERE id = ? AND creator = 0`, visitor); err != nil {
		return err
	}
	_, err := s.srv.Exec(`INSERT OR IGNORE INTO enrollments (visitor, via, by, space, invite, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		visitor, ViaInvite, nullStr(by), nullStr(space), nullStr(invite), NowMs())
	return err
}

// IsCreator says whether a visitor may create spaces when the server
// limits that to creators.
func (s *Store) IsCreator(visitor string) bool {
	var c bool
	s.srv.QueryRow(`SELECT creator FROM visitors WHERE id = ?`, visitor).Scan(&c)
	return c
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Enrolled is one visitor in an enrollment tree.
type Enrolled struct {
	Visitor   string `json:"visitor"`
	Via       string `json:"via"` // invite, code, or "" with no record: from before v0.27, or never invited
	By        string `json:"by,omitempty"`
	Space     string `json:"space,omitempty"`
	Invite    string `json:"invite,omitempty"`
	Code      string `json:"code,omitempty"`
	CodeLabel string `json:"codeLabel,omitempty"`
	Created   int64  `json:"created,omitempty"` // ms, when they got in
	Gone      bool   `json:"gone,omitempty"`    // the visitor was deleted
	Depth     int    `json:"depth"`             // below: 1 for those this visitor brought in
}

func (s *Store) enrolled(id string) (Enrolled, bool, error) {
	e := Enrolled{Visitor: id}
	var by, space, invite, code, codeLabel sql.NullString
	var created sql.NullInt64
	err := s.srv.QueryRow(`SELECT e.via, e.by, e.space, e.invite, e.code, c.label, e.created_at FROM enrollments e
		LEFT JOIN enroll_codes c ON c.id = e.code WHERE e.visitor = ?`, id).
		Scan(&e.Via, &by, &space, &invite, &code, &codeLabel, &created)
	known := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return e, false, err
	}
	e.By, e.Space, e.Invite, e.Code, e.CodeLabel, e.Created = by.String, space.String, invite.String, code.String, codeLabel.String, created.Int64
	e.Gone = !s.VisitorExists(id)
	return e, known || !e.Gone, nil
}

// MaxTreeBelow caps how many visitors Tree lists below one.
const MaxTreeBelow = 10000

// Tree is how a visitor became a creator, all the way up: chain[0] is the
// visitor, then whoever minted the invite they came in with, and so on to
// a code or a visitor with no record. below
// is everyone they brought in, and everyone those brought in, depth first.
// ok is false for a visitor that never existed.
func (s *Store) Tree(id string) (chain, below []Enrolled, ok bool, err error) {
	seen := map[string]bool{}
	for cur := id; cur != "" && !seen[cur]; {
		seen[cur] = true
		e, known, err := s.enrolled(cur)
		if err != nil {
			return nil, nil, false, err
		}
		if cur == id && !known {
			return nil, nil, false, nil
		}
		chain = append(chain, e)
		cur = e.By
	}
	var walk func(parent string, depth int) error
	walk = func(parent string, depth int) error {
		rows, err := s.srv.Query(`SELECT visitor FROM enrollments WHERE by = ? ORDER BY created_at`, parent)
		if err != nil {
			return err
		}
		var kids []string
		for rows.Next() {
			var k string
			rows.Scan(&k)
			kids = append(kids, k)
		}
		rows.Close()
		for _, k := range kids {
			if seen[k] || len(below) >= MaxTreeBelow {
				continue
			}
			seen[k] = true
			e, _, err := s.enrolled(k)
			if err != nil {
				return err
			}
			e.Depth = depth
			below = append(below, e)
			if err := walk(k, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return chain, below, true, walk(id, 1)
}

// pruneEnrollments drops codes that ended unused a day ago, and the records
// of deleted visitors who brought nobody in, so a chain through a deleted
// visitor still reads while someone below them exists. Used codes stay
// while a record names them.
func (s *Store) pruneEnrollments() {
	s.srv.Exec(`DELETE FROM enroll_codes WHERE used_at IS NULL AND expires < ?`, NowMs()-24*3600*1000)
	for {
		r, err := s.srv.Exec(`DELETE FROM enrollments WHERE visitor NOT IN (SELECT id FROM visitors)
			AND visitor NOT IN (SELECT by FROM enrollments WHERE by IS NOT NULL)`)
		if n, _ := r.RowsAffected(); err != nil || n == 0 {
			break
		}
	}
	s.srv.Exec(`DELETE FROM enroll_codes WHERE used_at IS NOT NULL AND id NOT IN (SELECT code FROM enrollments WHERE code IS NOT NULL)`)
}
