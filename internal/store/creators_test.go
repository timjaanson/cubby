package store

import (
	"testing"

	"github.com/timjaanson/cubby/internal/auth"
)

// A creator with nothing stored is kept as long as any visitor; a guest
// with nothing stored goes after 30 days.
func TestEmptyCreatorKept(t *testing.T) {
	s, _, _ := testStore(t)
	_, code, err := s.CreateEnrollCode("", 3600_000)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := auth.NewSigner()
	creator, _, err := s.UseEnrollCode(k.Key, "", code)
	if err != nil {
		t.Fatal(err)
	}
	guest := newVisitor(t, s)
	old := nowS() - 60*24*3600
	s.srv.Exec(`UPDATE visitors SET last_seen_at = ? WHERE id IN (?, ?)`, old, creator, guest)
	if rep, _ := s.Cleanup(); rep.Visitors != 1 || !s.VisitorExists(creator) || s.VisitorExists(guest) {
		t.Fatalf("cleanup %+v: creator %v guest %v", rep, s.VisitorExists(creator), s.VisitorExists(guest))
	}
}
