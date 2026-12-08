package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timjaanson/cubby/internal/config"
	"github.com/timjaanson/cubby/internal/store"
)

type tarEntry struct {
	name, body string
	typ        byte
}

func tarOf(t *testing.T, gz bool, entries ...tarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	var zw *gzip.Writer
	tw := tar.NewWriter(&buf)
	if gz {
		zw = gzip.NewWriter(&buf)
		tw = tar.NewWriter(zw)
	}
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o644, Size: int64(len(e.body))}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if typ == tar.TypeSymlink {
			h.Linkname = "/etc/passwd"
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(e.body))
	}
	tw.Close()
	if zw != nil {
		zw.Close()
	}
	return buf.String()
}

func (c *tc) deploy(space, tok, archive string) (int, string) {
	c.t.Helper()
	st, _, b := c.req("PUT", "/v1/"+space+"/site", archive, "Authorization", "Bearer "+tok)
	return st, b
}

func TestSiteServing(t *testing.T) {
	c := newTest(t)
	const space = "site-cedar-pilot-mango"
	tok := c.create(`{"name":"`+space+`"}`, "").Token // private: the site is still public

	// Nothing deployed yet.
	if st, _, _ := c.req("GET", "/s/"+space+"/", ""); st != 404 {
		t.Fatalf("no site: %d", st)
	}
	if st, _, b := c.req("GET", "/v1/"+space+"/site", "", "Authorization", "Bearer "+tok); st != 404 || errCode(b) != "no_site" {
		t.Fatalf("info before deploy: %d %s", st, b)
	}

	st, b := c.deploy(space, tok, tarOf(t, true,
		tarEntry{name: "./", typ: tar.TypeDir},
		tarEntry{name: "./index.html", body: "<h1>home</h1>"},
		tarEntry{name: "./app.js", body: "console.log(1)"},
		tarEntry{name: "./docs/", typ: tar.TypeDir},
		tarEntry{name: "./docs/index.html", body: "docs"},
		tarEntry{name: "./files/report.pdf", body: "%PDF-1.4"},
		tarEntry{name: "./.env", body: "SECRET=1"},
		tarEntry{name: "./.git/config", body: "x"},
		tarEntry{name: "./404.html", body: "custom missing"},
	))
	var info struct {
		URL   string
		Files int
		Bytes int64
		By    string
	}
	json.Unmarshal([]byte(b), &info)
	if st != 200 || info.Files != 5 || info.URL != c.url+"/s/"+space+"/" {
		t.Fatalf("deploy: %d %s", st, b)
	}

	get := func(path string) (int, http.Header, string) {
		t.Helper()
		return c.req("GET", "/s/"+space+path, "")
	}
	if st, h, b := get("/"); st != 200 || b != "<h1>home</h1>" || !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Fatalf("index: %d %q %s", st, b, h.Get("Content-Type"))
	}
	if st, h, _ := get("/app.js"); st != 200 || !strings.Contains(h.Get("Content-Type"), "javascript") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("js: %d %v", st, h)
	}
	if st, _, b := get("/docs/"); st != 200 || b != "docs" {
		t.Fatalf("dir index: %d %q", st, b)
	}
	// A directory without its slash, and the site root without one, redirect.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for path, want := range map[string]string{"/s/" + space + "/docs?x=1": "/s/" + space + "/docs/?x=1", "/s/" + space: "/s/" + space + "/"} {
		resp, err := noFollow.Get(c.url + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 301 || resp.Header.Get("Location") != want {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	// Dotfiles were left out, missing paths get the site's 404.html, and
	// odd paths never leave the site.
	for _, p := range []string{"/.env", "/.git/config", "/nope", "/files/", "/app.js/", "/../" + space + "/app.js", "//app.js", "/docs/../app.js", "/%2e%2e/x"} {
		if st, _, b := get(p); st != 404 || b != "custom missing" {
			t.Fatalf("%s: %d %q", p, st, b)
		}
	}
	// No listing of a directory without index.html.
	if st, _, _ := get("/files/"); st != 404 {
		t.Fatalf("listing: %d", st)
	}
	if st, h, b := get("/files/report.pdf"); st != 200 || b != "%PDF-1.4" || h.Get("Content-Type") != "application/pdf" {
		t.Fatalf("pdf: %d %q %s", st, b, h.Get("Content-Type"))
	}
	// ETag, 304 and ranges.
	_, h, _ := get("/app.js")
	if st, _, _ := c.req("GET", "/s/"+space+"/app.js", "", "If-None-Match", h.Get("ETag")); st != 304 {
		t.Fatalf("304: %d", st)
	}
	if st, _, b := c.req("GET", "/s/"+space+"/app.js", "", "Range", "bytes=0-6"); st != 206 || b != "console" {
		t.Fatalf("range: %d %q", st, b)
	}
	if st, _, _ := c.req("POST", "/s/"+space+"/app.js", "x"); st != 405 {
		t.Fatalf("post: %d", st)
	}

	// A new deploy replaces the old one whole, with a new ETag.
	st, b = c.deploy(space, tok, tarOf(t, false, tarEntry{name: "index.html", body: "v2"}))
	if st != 200 {
		t.Fatalf("redeploy: %d %s", st, b)
	}
	if st, h2, b := get("/"); st != 200 || b != "v2" || h2.Get("ETag") == h.Get("ETag") {
		t.Fatalf("after redeploy: %d %q", st, b)
	}
	if st, _, b := get("/app.js"); st != 404 || b != "404 page not found\n" {
		t.Fatalf("old file: %d %q", st, b)
	}
	if dirs, _ := os.ReadDir(filepath.Join(c.cfg.Server.DataDir, "sites", space)); len(dirs) != 1 {
		t.Fatalf("old deploy kept: %v", dirs)
	}

	// Taking it down, then dropping the space, leaves nothing behind.
	if st, _, b := c.req("DELETE", "/v1/"+space+"/site", "", "Authorization", "Bearer "+tok); st != 200 || !strings.Contains(b, `"removed":true`) {
		t.Fatalf("rm: %d %s", st, b)
	}
	if st, _, _ := get("/"); st != 404 {
		t.Fatalf("after rm: %d", st)
	}
	c.deploy(space, tok, tarOf(t, false, tarEntry{name: "index.html", body: "v3"}))
	if st, _, _ := c.req("DELETE", "/v1/"+space, "", "Authorization", "Bearer "+tok); st != 200 {
		t.Fatal("drop")
	}
	if st, _, _ := get("/"); st != 404 {
		t.Fatalf("after drop: %d", st)
	}
	if _, err := os.Stat(filepath.Join(c.cfg.Server.DataDir, "sites", space)); !os.IsNotExist(err) {
		t.Fatalf("site files left after drop: %v", err)
	}
}

func TestSiteSurvivesRestart(t *testing.T) {
	c := newTest(t)
	const space = "keep-cedar-pilot-mango"
	tok := c.create(`{"name":"`+space+`"}`, "").Token
	if st, b := c.deploy(space, tok, tarOf(t, true, tarEntry{name: "index.html", body: "hi"})); st != 200 {
		t.Fatalf("deploy: %d %s", st, b)
	}
	// A second server on the same data finds it.
	st2, err := store.Open(c.cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(c.cfg, st2, nil))
	t.Cleanup(func() { ts.Close(); st2.Close() })
	reopened := &tc{t: t, url: ts.URL, store: st2, cfg: c.cfg}
	if st, _, b := reopened.req("GET", "/s/"+space+"/", ""); st != 200 || b != "hi" {
		t.Fatalf("after reopen: %d %q", st, b)
	}
}

func TestSiteRules(t *testing.T) {
	c := newTest(t, creatorsOnly)
	const space = "rule-cedar-pilot-mango"
	st, b, owner := c.register(`{"enroll":"`+c.enrollCode()+`"}`, nil)
	if st != 201 {
		t.Fatalf("register: %d %s", st, b)
	}
	c.create(`{"name":"`+space+`","anyone":"all"}`, owner)
	site := tarOf(t, false, tarEntry{name: "index.html", body: "x"})

	// Members who aren't owners can't deploy, even at level all.
	guest, _ := c.anon()
	if st, b := c.deploy(space, guest, site); st != 403 || errCode(b) != "owner_only" {
		t.Fatalf("guest deploy: %d %s", st, b)
	}
	// An owner the operator didn't make a creator can't either.
	coTok, coID := c.anon()
	if st, _, b := c.req("PUT", "/v1/"+space+"/members/"+coID, `{"access":"owner"}`, "Authorization", "Bearer "+owner); st != 200 {
		t.Fatalf("make owner: %d %s", st, b)
	}
	if st, b := c.deploy(space, coTok, site); st != 403 || errCode(b) != "create_not_allowed" {
		t.Fatalf("non-creator owner: %d %s", st, b)
	}
	// But they may take it down: removing needs only ownership.
	if st, b := c.deploy(space, owner, site); st != 200 {
		t.Fatalf("creator deploy: %d %s", st, b)
	}
	if st, _, b := c.req("GET", "/v1/"+space+"/site", ""); st != 200 || !strings.Contains(b, `"files":1`) {
		t.Fatalf("info for anyone who sees the space: %d %s", st, b)
	}
	if st, _, b := c.req("DELETE", "/v1/"+space+"/site", "", "Authorization", "Bearer "+coTok); st != 200 {
		t.Fatalf("co-owner rm: %d %s", st, b)
	}

	bad := map[string]string{
		"symlink":  tarOf(t, false, tarEntry{name: "a", typ: tar.TypeSymlink}),
		"dotdot":   tarOf(t, false, tarEntry{name: "../escape.html", body: "x"}),
		"absolute": tarOf(t, false, tarEntry{name: "/etc/x", body: "x"}),
		"not tar":  "hello, this is not an archive at all, just some text that goes on" + strings.Repeat(".", 600),
		"empty":    "",
	}
	for name, body := range bad {
		if st, b := c.deploy(space, owner, body); st != 400 || errCode(b) != "bad_archive" {
			t.Fatalf("%s: %d %s", name, st, b)
		}
	}
	if dirs, _ := os.ReadDir(filepath.Join(c.cfg.Server.DataDir, "sites", space)); len(dirs) != 0 {
		t.Fatalf("failed deploys left files: %v", dirs)
	}
}

func TestSiteLimits(t *testing.T) {
	c := newTest(t, func(cfg *config.Config) {
		cfg.Limits.MaxSiteBytes = 1000
		cfg.Limits.MaxSiteFiles = 2
	})
	const space = "size-cedar-pilot-mango"
	tok := c.create(`{"name":"`+space+`"}`, "").Token
	big := tarOf(t, true, tarEntry{name: "big.bin", body: strings.Repeat("x", 1001)})
	if st, b := c.deploy(space, tok, big); st != 413 || errCode(b) != "site_too_large" {
		t.Fatalf("big: %d %s", st, b)
	}
	many := tarOf(t, true, tarEntry{name: "a", body: "1"}, tarEntry{name: "b", body: "2"}, tarEntry{name: "c", body: "3"})
	if st, b := c.deploy(space, tok, many); st != 413 || !strings.Contains(b, `"what":"files"`) {
		t.Fatalf("many: %d %s", st, b)
	}
	// The body itself is capped too: an uncompressed tar of 900 bytes of
	// content is over 1000 bytes on the wire.
	wire := tarOf(t, false, tarEntry{name: "a", body: strings.Repeat("x", 900)})
	if st, b := c.deploy(space, tok, wire); st != 413 {
		t.Fatalf("wire: %d %s", st, b)
	}

	off := newTest(t, func(cfg *config.Config) { cfg.Server.Sites = false })
	tok = off.create(`{"name":"`+space+`"}`, "").Token
	if st, b := off.deploy(space, tok, tarOf(t, false, tarEntry{name: "index.html", body: "x"})); st != 404 || errCode(b) != "sites_off" {
		t.Fatalf("off: %d %s", st, b)
	}
}
