package store

import (
	"testing"

	"github.com/timjaanson/cubby/internal/auth"
)

// newVisitor registers a fresh key as a new visitor.
func newVisitor(t *testing.T, s *Store) string {
	t.Helper()
	k, err := auth.NewSigner()
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := s.NewVisitor(k.Key, "")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDeviceKeys(t *testing.T) {
	s, _, _ := testStore(t)
	k, _ := auth.NewEdSigner()
	id, created, err := s.NewVisitor(k.Key, "phone")
	if err != nil || !created {
		t.Fatal(err)
	}
	if again, created, _ := s.NewVisitor(k.Key, ""); again != id || created {
		t.Fatalf("again: %s %v", again, created)
	}
	v, key, err := s.DeviceKey(k.Key.ID)
	if err != nil || v != id || key.ID != k.Key.ID || key.Alg != "EdDSA" {
		t.Fatalf("device key: %s %+v %v", v, key, err)
	}
	if v, key, _ := s.DeviceKey("nope"); v != "" || key != nil {
		t.Fatal("unknown device")
	}
}
