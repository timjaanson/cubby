package store

import (
	"testing"

	"github.com/timjaanson/cubby/internal/auth"
	"github.com/timjaanson/cubby/internal/config"
)

// On an invite-only server a visitor with nothing stored yet is kept as
// long as any visitor, not swept after 30 days.
func TestEmptyVisitorKeptWhenInviteOnly(t *testing.T) {
	s, _, _ := testStore(t)
	_, code, err := s.CreateEnrollCode("", 3600_000)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := auth.NewSigner()
	id, _, err := s.NewVisitorWithCode(k.Key, "", code)
	if err != nil {
		t.Fatal(err)
	}
	old := nowS() - 60*24*3600
	s.srv.Exec(`UPDATE visitors SET last_seen_at = ? WHERE id = ?`, old, id)
	s.cfg.Server.Enroll = config.EnrollInvite
	if rep, _ := s.Cleanup(); rep.Visitors != 0 || !s.VisitorExists(id) {
		t.Fatalf("invite-only swept an empty visitor: %+v", rep)
	}
	s.cfg.Server.Enroll = config.EnrollOpen
	if rep, _ := s.Cleanup(); rep.Visitors != 1 || s.VisitorExists(id) {
		t.Fatalf("open kept an empty 60-day-idle visitor: %+v", rep)
	}
}

// Records of deleted visitors go once nobody below needs them to read a
// chain.
func TestPruneEnrollments(t *testing.T) {
	s, _, _ := testStore(t)
	mk := func(by string) string {
		k, _ := auth.NewSigner()
		id, _, _ := s.NewVisitor(k.Key, "")
		via := ViaOpen
		if by != "" {
			via = ViaInvite
		}
		s.RecordEnrollment(id, via, by, "", "")
		return id
	}
	top := mk("")
	mid := mk(top)
	leaf := mk(mid)
	lone := mk("")
	for _, id := range []string{top, mid, lone} {
		s.PurgeVisitor(id)
	}
	s.pruneEnrollments()
	chain, _, ok, _ := s.Tree(leaf)
	if !ok || len(chain) != 3 || !chain[1].Gone || !chain[2].Gone {
		t.Fatalf("chain through deleted visitors: %+v", chain)
	}
	if _, _, ok, _ := s.Tree(lone); ok {
		t.Fatal("a deleted visitor who brought nobody in is still recorded")
	}
	s.PurgeVisitor(leaf)
	s.pruneEnrollments()
	var n int
	s.srv.QueryRow(`SELECT count(*) FROM enrollments`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d records left after the whole chain went", n)
	}
}
