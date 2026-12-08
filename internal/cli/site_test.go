package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timjaanson/cubby/internal/config"
	"github.com/timjaanson/cubby/internal/server"
	"github.com/timjaanson/cubby/internal/store"
)

func TestCLISite(t *testing.T) {
	cfg := config.Default()
	cfg.Server.Create = config.CreateAnyone
	cfg.Server.DataDir = t.TempDir()
	cfg.Server.RateLimits = new(bool)
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.New(cfg, st, nil))
	t.Cleanup(func() { ts.Close(); st.Close() })
	t.Setenv("CUBBY_SERVER", ts.URL)
	home := t.TempDir()

	src := t.TempDir()
	for name, body := range map[string]string{
		"index.html": "<p>hi</p>", "css/site.css": "p{}", ".env": "SECRET", ".git/HEAD": "ref",
	} {
		os.MkdirAll(filepath.Dir(filepath.Join(src, name)), 0o755)
		os.WriteFile(filepath.Join(src, name), []byte(body), 0o644)
	}
	space, code := cli(t, home, "new", "site")
	if code != 0 {
		t.Fatalf("new: %d %s", code, space)
	}
	url, code := cli(t, home, "site", "deploy", space, src)
	if code != 0 || url != ts.URL+"/s/"+space+"/" {
		t.Fatalf("deploy: %d %q", code, url)
	}
	get := func(u string) (int, string) {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if s, b := get(url + "css/site.css"); s != 200 || b != "p{}" {
		t.Fatalf("css: %d %q", s, b)
	}
	if s, _ := get(url + ".env"); s != 404 {
		t.Fatalf(".env: %d", s)
	}
	if out, code := cli(t, home, "site", "info", space); code != 0 || !strings.Contains(out, `"files": 2`) {
		t.Fatalf("info: %d %s", code, out)
	}
	if _, code := cli(t, home, "site", "rm", space); code != 0 {
		t.Fatalf("rm: %d", code)
	}
	if s, _ := get(url); s != 404 {
		t.Fatalf("after rm: %d", s)
	}
	if _, code := cli(t, home, "site", "info", space); code == 0 {
		t.Fatal("info after rm should fail")
	}
}
