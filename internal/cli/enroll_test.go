package cli

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/timjaanson/cubby/internal/config"
	"github.com/timjaanson/cubby/internal/server"
	"github.com/timjaanson/cubby/internal/store"
)

func cliServer(t *testing.T, enroll string) *store.Store {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Enroll = enroll
	cfg.Server.DataDir = t.TempDir()
	cfg.Server.RateLimits = new(bool)
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.New(cfg, st, nil))
	t.Cleanup(func() { ts.Close(); st.Close() })
	t.Setenv("CUBBY_SERVER", ts.URL)
	return st
}

// On an invite-only server a fresh CLI gets in with an enrollment code or
// an invite link, and nothing else.
func TestCLIInviteOnly(t *testing.T) {
	st := cliServer(t, config.EnrollInvite)
	owner, member, stranger := t.TempDir(), t.TempDir(), t.TempDir()
	if _, code := cli(t, stranger, "new"); code != 3 {
		t.Fatalf("new without enrolling: %d", code)
	}
	_, code, _ := st.CreateEnrollCode("", 3600_000)
	id, c := cli(t, owner, "join", "https://example.com/page#enroll="+code)
	if c != 0 || !strings.HasPrefix(id, "u_") {
		t.Fatalf("join with code: %d %q", c, id)
	}
	if _, c := cli(t, owner, "join", code); c != 5 {
		t.Fatalf("code on a CLI that already is a visitor: %d", c)
	}
	space, c := cli(t, owner, "new", "club")
	if c != 0 {
		t.Fatalf("new after enrolling: %d %q", c, space)
	}
	link, _ := cli(t, owner, "invite", "new", space, "--access", "post", "--link", "https://example.com/")
	if out, c := cli(t, member, "join", link); c != 0 || out != "post" {
		t.Fatalf("fresh CLI joins by link: %d %q", c, out)
	}
	if _, c := cli(t, member, "new"); c != 0 {
		t.Fatalf("member creates a space: %d", c)
	}
}

func TestCLIClaim(t *testing.T) {
	st := cliServer(t, config.EnrollOpen)
	a, b := t.TempDir(), t.TempDir()
	space, _ := cli(t, a, "new", "--anyone", "all")
	key := space + "/shared/job.1"

	// Without a command: the first wins, the second learns who holds it.
	if out, c := cli(t, a, "claim", key, "--ttl", "20s"); c != 0 || out == "" {
		t.Fatalf("claim: %d %q", c, out)
	}
	if _, c := cli(t, b, "claim", key); c != 2 {
		t.Fatalf("second claim: %d", c)
	}
	cli(t, a, "del", key)

	// A command that fails releases the key for another try.
	if _, c := cli(t, b, "claim", key, "--", "sh", "-c", "exit 3"); c != 3 {
		t.Fatalf("failing command: %d", c)
	}
	if _, c := cli(t, a, "get", key); c != 1 {
		t.Fatalf("key kept after a failed command: %d", c)
	}
	// One that succeeds marks it done, for good.
	if out, c := cli(t, a, "claim", key, "--", "sh", "-c", `test "$KV_CLAIM" = "`+key+`"`); c != 0 {
		t.Fatalf("succeeding command: %d %q", c, out)
	}
	if out, _ := cli(t, a, "get", key); out != `{"state":"done"}` {
		t.Fatalf("done value: %q", out)
	}
	if _, c := cli(t, b, "claim", key, "--", "true"); c != 2 {
		t.Fatalf("claim of a done key: %d", c)
	}

	// Losing the key mid-run stops the command and exits 2.
	key2 := space + "/shared/job.2"
	go func() {
		time.Sleep(time.Second)
		st.Write(context.Background(), store.WriteReq{Space: space, Area: "s", Key: "job.2", Writer: "admin"})
	}()
	start := time.Now()
	if _, c := cli(t, a, "claim", key2, "--ttl", "15s", "--", "sleep", "30"); c != 2 || time.Since(start) > 15*time.Second {
		t.Fatalf("lost claim: %d after %s", c, time.Since(start))
	}
}
