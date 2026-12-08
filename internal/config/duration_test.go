package config

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"3600": time.Hour, "90s": 90 * time.Second, "10m": 10 * time.Minute, "12h": 12 * time.Hour, "14d": 14 * 24 * time.Hour} {
		if d, err := ParseDuration(in); err != nil || d != want {
			t.Errorf("%q: %v %v", in, d, err)
		}
	}
	for _, in := range []string{"", "0", "-5", "1h30m", "1.5h", "7 d", "soon", "d"} {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
	if d, err := TTL(json.RawMessage(`60`)); err != nil || d != time.Minute {
		t.Fatal(d, err)
	}
	if d, err := TTL(json.RawMessage(`"2h"`)); err != nil || d != 2*time.Hour {
		t.Fatal(d, err)
	}
	if _, err := TTL(json.RawMessage(`"2026-01-01"`)); err == nil {
		t.Fatal("a date is not a duration")
	}
}
