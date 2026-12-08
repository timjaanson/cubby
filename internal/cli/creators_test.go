package cli

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/timjaanson/cubby/internal/config"
	"github.com/timjaanson/cubby/internal/server"
	"github.com/timjaanson/cubby/internal/store"
)

func cliServer(t *testing.T, create string) *store.Store {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Create = create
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

// Where only creators create, a fresh CLI writes in open spaces as a guest
// and creates spaces once the operator makes it a creator.
func TestCLICreatorsOnly(t *testing.T) {
	st := cliServer(t, config.CreateCreators)
	owner, member, guest := t.TempDir(), t.TempDir(), t.TempDir()
	if _, code := cli(t, owner, "new"); code != 3 {
		t.Fatalf("new as a guest: %d", code)
	}
	// The same CLI, already a guest, upgrades with a code and keeps its ID.
	before, _ := cli(t, owner, "whoami")
	_, code, _ := st.CreateEnrollCode("", 3600_000)
	if id, c := cli(t, owner, "join", "https://example.com/page#enroll="+code); c != 0 || id != before {
		t.Fatalf("join with code: %d %q, was %q", c, id, before)
	}
	space, c := cli(t, owner, "new", "club", "--anyone", "post")
	if c != 0 {
		t.Fatalf("new after enrolling: %d %q", c, space)
	}
	if _, c := cli(t, guest, "set", space+"/by/me/vote", "tacos"); c != 0 {
		t.Fatalf("guest writes in an open space: %d", c)
	}
	// An invite gives a level, not creating.
	link, _ := cli(t, owner, "invite", "new", space, "--access", "all", "--link", "https://example.com/")
	if out, c := cli(t, member, "join", link); c != 0 || out != "all" {
		t.Fatalf("fresh CLI joins by link: %d %q", c, out)
	}
	if _, c := cli(t, member, "new"); c != 3 {
		t.Fatalf("invited member creates a space: %d", c)
	}
	id, _ := cli(t, member, "whoami")
	if err := st.SetCreator(id, true, "test"); err != nil {
		t.Fatal(err)
	}
	if _, c := cli(t, member, "new"); c != 0 {
		t.Fatalf("member made a creator: %d", c)
	}
}

func TestCLIClaim(t *testing.T) {
	st := cliServer(t, config.CreateAnyone)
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
