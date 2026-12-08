package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/timjaanson/cubby/internal/auth"
	"github.com/timjaanson/cubby/internal/config"
	"github.com/timjaanson/cubby/internal/store"
)

func inviteOnly(c *config.Config) { c.Server.Enroll = config.EnrollInvite }

// register signs up a new key with body and returns the status, the
// answer, a token for the key and the key.
func (c *tc) register(body string) (int, string, string, *auth.Signer) {
	c.t.Helper()
	s, err := auth.NewSigner()
	if err != nil {
		c.t.Fatal(err)
	}
	st, _, b := c.req("POST", "/v1/visitors", body, "Authorization", "Bearer "+s.Token(c.url, 5*time.Minute, true))
	return st, b, s.Token(c.url, time.Hour, false), s
}

func (c *tc) admin(method, path string) (int, string) {
	c.t.Helper()
	rec := httptest.NewRecorder()
	New(c.cfg, c.store, nil).AdminHandler().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Code, rec.Body.String()
}

// enrolled makes a visitor through an admin enrollment code.
func (c *tc) enrolled() (tok, id string) {
	c.t.Helper()
	st, b := c.admin("POST", "/enroll?label=first")
	var ec struct{ Code string }
	json.Unmarshal([]byte(b), &ec)
	if st != 200 || !strings.HasPrefix(ec.Code, "enr_") {
		c.t.Fatalf("enroll: %d %s", st, b)
	}
	st, b, tok, _ = c.register(`{"enroll":"` + ec.Code + `"}`)
	var out struct{ ID string }
	json.Unmarshal([]byte(b), &out)
	if st != 201 {
		c.t.Fatalf("register with code: %d %s", st, b)
	}
	return tok, out.ID
}

func TestEnrollRequired(t *testing.T) {
	c := newTest(t, inviteOnly)
	if st, b, _, _ := c.register(``); st != 403 || errCode(b) != "enroll_required" {
		t.Fatalf("plain register on an invite-only server: %d %s", st, b)
	}
	// A key that already is a device registers again as itself.
	st, b := c.admin("POST", "/enroll")
	var ec struct{ Code string }
	json.Unmarshal([]byte(b), &ec)
	s, _ := auth.NewSigner()
	reg := func(body string) (int, string) {
		st, _, b := c.req("POST", "/v1/visitors", body, "Authorization", "Bearer "+s.Token(c.url, 5*time.Minute, true))
		return st, b
	}
	if st, b = reg(`{"enroll":"` + ec.Code + `"}`); st != 201 {
		t.Fatalf("with code: %d %s", st, b)
	}
	if st, b = reg(``); st != 200 {
		t.Fatalf("again, no code: %d %s", st, b)
	}
	// The code was used once.
	if st, b, _, _ := c.register(`{"enroll":"` + ec.Code + `"}`); st != 404 || errCode(b) != "enroll_code_invalid" {
		t.Fatalf("code used twice: %d %s", st, b)
	}
	if st, b, _, _ := c.register(`{"enroll":"enr_nope"}`); st != 404 || errCode(b) != "enroll_code_invalid" {
		t.Fatalf("junk code: %d %s", st, b)
	}
	if st, b, _, _ := c.register(`{"invite":"inv_x"}`); st != 400 {
		t.Fatalf("invite without space: %d %s", st, b)
	}
	// Pairing still adds devices to an existing visitor.
	tok, id := c.enrolled()
	st, _, b = c.req("POST", "/v1/me/pairing-codes", ``, bearer(tok)...)
	var pc struct{ Code string }
	json.Unmarshal([]byte(b), &pc)
	s2, _ := auth.NewSigner()
	st, _, b = c.req("POST", "/v1/pair", `{"code":"`+pc.Code+`"}`, "Authorization", "Bearer "+s2.Token(c.url, 5*time.Minute, true))
	if st != 201 || !strings.Contains(b, id) {
		t.Fatalf("pair on an invite-only server: %d %s", st, b)
	}
}

func TestEnrollThroughInvite(t *testing.T) {
	c := newTest(t, inviteOnly)
	c.cfg.Server.RateLimits = new(bool)
	ownerTok, owner := c.enrolled()
	sp := c.create(`{"prefix":"club"}`, ownerTok)
	_, inv := c.mint(sp.Space, ownerTok, `{"access":"post"}`)

	st, b, aTok, _ := c.register(`{"space":"` + sp.Space + `","invite":"` + inv + `"}`)
	if st != 201 {
		t.Fatalf("register with invite: %d %s", st, b)
	}
	var a struct{ ID string }
	json.Unmarshal([]byte(b), &a)
	if st, _, b := c.req("GET", "/v1/"+sp.Space, ``, bearer(aTok)...); st != 200 || !strings.Contains(b, `"access":"post"`) {
		t.Fatalf("member after registering: %d %s", st, b)
	}
	// Joining again with the same invite changes nothing.
	if st, _, b := c.join(sp.Space, inv, aTok); st != 200 {
		t.Fatalf("join after register: %d %s", st, b)
	}
	// A visitor who came in through an invite creates spaces like anyone.
	aSpace := c.create(``, aTok)
	_, inv2 := c.mint(aSpace.Space, aTok, ``)
	st, b, _, _ = c.register(`{"space":"` + aSpace.Space + `","invite":"` + inv2 + `"}`)
	var bb struct{ ID string }
	json.Unmarshal([]byte(b), &bb)
	if st != 201 {
		t.Fatalf("second level: %d %s", st, b)
	}

	// A bad invite or space makes no visitor.
	_, before := c.store.VisitorCounts()
	for _, body := range []string{
		`{"space":"` + sp.Space + `","invite":"inv_` + strings.Repeat("a", 43) + `"}`,
		`{"space":"gone-cedar-pilot-mango-frost","invite":"` + inv + `"}`,
	} {
		if st, b, _, _ := c.register(body); st != 404 || errCode(b) != "invite_invalid" {
			t.Fatalf("bad invite %s: %d %s", body, st, b)
		}
	}
	all, after := c.store.VisitorCounts()
	if after != before || all != 3 {
		t.Fatalf("visitors after bad invites: %d (%d storing, was %d)", all, after, before)
	}

	// The tree, from the bottom: b <- a <- owner (code).
	st, b = c.admin("GET", "/visitors/"+bb.ID+"/tree")
	var tr struct{ Chain, Below []store.Enrolled }
	json.Unmarshal([]byte(b), &tr)
	if st != 200 || len(tr.Chain) != 3 || tr.Chain[0].By != a.ID || tr.Chain[1].By != owner || tr.Chain[1].Space != sp.Space ||
		tr.Chain[2].Via != store.ViaCode || tr.Chain[2].CodeLabel != "first" || len(tr.Below) != 0 {
		t.Fatalf("tree up: %d %s", st, b)
	}
	// From the top: a at depth 1, b at depth 2.
	st, b = c.admin("GET", "/visitors/"+owner+"/tree")
	json.Unmarshal([]byte(b), &tr)
	if len(tr.Below) != 2 || tr.Below[0].Visitor != a.ID || tr.Below[0].Depth != 1 || tr.Below[1].Visitor != bb.ID || tr.Below[1].Depth != 2 {
		t.Fatalf("tree down: %s", b)
	}
	// Purging a keeps the chain readable through them.
	if st, b := c.admin("DELETE", "/visitors/"+a.ID); st != 200 {
		t.Fatalf("purge: %d %s", st, b)
	}
	if st, _, _ := c.req("GET", "/v1/me", ``, bearer(aTok)...); st != 401 {
		t.Fatalf("purged visitor's token still works: %d", st)
	}
	_, b = c.admin("GET", "/visitors/"+bb.ID+"/tree")
	json.Unmarshal([]byte(b), &tr)
	if len(tr.Chain) != 3 || !tr.Chain[1].Gone || tr.Chain[2].Visitor != owner {
		t.Fatalf("tree through a purged visitor: %s", b)
	}
	if st, b := c.admin("GET", "/visitors/u_aaaaaaaaaaaaaaaa/tree"); st != 404 {
		t.Fatalf("unknown visitor tree: %d %s", st, b)
	}
}

// On an open server, registering with an invite joins too and is
// recorded; a failed invite still refuses, so the page sees why.
func TestOpenEnrollRecords(t *testing.T) {
	c := newTest(t)
	tok, id := c.anon()
	sp := c.create(``, tok)
	_, inv := c.mint(sp.Space, tok, ``)
	st, b, _, _ := c.register(`{"space":"` + sp.Space + `","invite":"` + inv + `"}`)
	var out struct{ ID string }
	json.Unmarshal([]byte(b), &out)
	if st != 201 {
		t.Fatalf("%d %s", st, b)
	}
	_, b = c.admin("GET", "/visitors/"+out.ID+"/tree")
	var tr struct{ Chain []store.Enrolled }
	json.Unmarshal([]byte(b), &tr)
	if len(tr.Chain) != 2 || tr.Chain[0].Via != store.ViaInvite || tr.Chain[1].Visitor != id || tr.Chain[1].Via != store.ViaOpen {
		t.Fatalf("open tree: %s", b)
	}
}
