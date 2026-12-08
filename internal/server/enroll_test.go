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

func creatorsOnly(c *config.Config) { c.Server.Create = config.CreateInvited }

// register signs up a key with body (a new one unless s is given) and
// returns the status, the answer and a token for the key.
func (c *tc) register(body string, s *auth.Signer) (int, string, string) {
	c.t.Helper()
	if s == nil {
		var err error
		if s, err = auth.NewSigner(); err != nil {
			c.t.Fatal(err)
		}
	}
	st, _, b := c.req("POST", "/v1/visitors", body, "Authorization", "Bearer "+s.Token(c.url, 5*time.Minute, true))
	return st, b, s.Token(c.url, time.Hour, false)
}

func (c *tc) admin(method, path string) (int, string) {
	c.t.Helper()
	rec := httptest.NewRecorder()
	New(c.cfg, c.store, nil).AdminHandler().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Code, rec.Body.String()
}

func (c *tc) enrollCode() string {
	c.t.Helper()
	st, b := c.admin("POST", "/enroll?label=first")
	var ec struct{ Code string }
	json.Unmarshal([]byte(b), &ec)
	if st != 200 || !strings.HasPrefix(ec.Code, "enr_") {
		c.t.Fatalf("enroll: %d %s", st, b)
	}
	return ec.Code
}

// creator makes a visitor through an admin enrollment code.
func (c *tc) creator() (tok, id string) {
	c.t.Helper()
	st, b, tok := c.register(`{"enroll":"`+c.enrollCode()+`"}`, nil)
	var out struct {
		ID      string
		Creator bool
	}
	json.Unmarshal([]byte(b), &out)
	if st != 201 || !out.Creator {
		c.t.Fatalf("register with code: %d %s", st, b)
	}
	return tok, out.ID
}

func TestGuestsWriteButDontCreate(t *testing.T) {
	c := newTest(t, creatorsOnly)
	c.cfg.Server.RateLimits = new(bool)
	ownerTok, _ := c.creator()
	poll := c.create(`{"prefix":"poll","anyone":"post"}`, ownerTok)

	// A stranger registers freely and votes in the open space.
	st, b, guest := c.register(``, nil)
	if st != 201 || !strings.Contains(b, `"creator":false`) {
		t.Fatalf("guest register: %d %s", st, b)
	}
	if st, _, b := c.req("PUT", "/v1/"+poll.Space+"/by/me/vote", `"tacos"`, bearer(guest)...); st != 201 {
		t.Fatalf("guest vote: %d %s", st, b)
	}
	// But can't start a space.
	if st, _, b := c.req("POST", "/v1/spaces", ``, bearer(guest)...); st != 403 || errCode(b) != "create_not_allowed" {
		t.Fatalf("guest create: %d %s", st, b)
	}
	if _, _, b := c.req("GET", "/v1/me", ``, bearer(guest)...); !strings.Contains(b, `"creator":false`) {
		t.Fatalf("me: %s", b)
	}
	// Redeeming any invite makes them a creator.
	_, inv := c.mint(poll.Space, ownerTok, `{"access":"read"}`)
	if st, _, b := c.join(poll.Space, inv, guest); st != 200 {
		t.Fatalf("join: %d %s", st, b)
	}
	c.create(``, guest)

	// On a server that lets anyone create, a plain visitor can.
	any := newTest(t)
	tok, _ := any.anon()
	any.create(``, tok)
}

func TestEnrollCodes(t *testing.T) {
	c := newTest(t, creatorsOnly)
	code := c.enrollCode()
	// A guest's own key upgrades with the code, keeping its visitor.
	s, _ := auth.NewSigner()
	_, b, tok := c.register(``, s)
	var g struct{ ID string }
	json.Unmarshal([]byte(b), &g)
	if st, b, _ := c.register(`{"enroll":"`+code+`"}`, s); st != 200 || !strings.Contains(b, g.ID) || !strings.Contains(b, `"creator":true`) {
		t.Fatalf("upgrade: %d %s", st, b)
	}
	c.create(``, tok)
	// Used once; a creator sending another code leaves it unused.
	if st, b, _ := c.register(`{"enroll":"`+code+`"}`, nil); st != 404 || errCode(b) != "enroll_code_invalid" {
		t.Fatalf("code used twice: %d %s", st, b)
	}
	code2 := c.enrollCode()
	if st, _, _ := c.register(`{"enroll":"`+code2+`"}`, s); st != 200 {
		t.Fatalf("creator with a code: %d", st)
	}
	if st, _, _ := c.register(`{"enroll":"`+code2+`"}`, nil); st != 201 {
		t.Fatal("the code was spent on someone who didn't need it")
	}
	if st, b, _ := c.register(`{"enroll":"enr_nope"}`, nil); st != 404 || errCode(b) != "enroll_code_invalid" {
		t.Fatalf("junk code: %d %s", st, b)
	}
	if st, b, _ := c.register(`{"invite":"inv_x"}`, nil); st != 400 {
		t.Fatalf("invite without space: %d %s", st, b)
	}
}

func TestCreatorTree(t *testing.T) {
	c := newTest(t, creatorsOnly)
	c.cfg.Server.RateLimits = new(bool)
	ownerTok, owner := c.creator()
	sp := c.create(`{"prefix":"club"}`, ownerTok)
	_, inv := c.mint(sp.Space, ownerTok, `{"access":"post"}`)

	// Registering with an invite joins and makes a creator in one step.
	st, b, aTok := c.register(`{"space":"`+sp.Space+`","invite":"`+inv+`"}`, nil)
	var a struct {
		ID      string
		Creator bool
	}
	json.Unmarshal([]byte(b), &a)
	if st != 201 || !a.Creator {
		t.Fatalf("register with invite: %d %s", st, b)
	}
	if st, _, b := c.req("GET", "/v1/"+sp.Space, ``, bearer(aTok)...); st != 200 || !strings.Contains(b, `"access":"post"`) {
		t.Fatalf("member after registering: %d %s", st, b)
	}
	aSpace := c.create(``, aTok)
	_, inv2 := c.mint(aSpace.Space, aTok, ``)
	bTok, _ := c.anon()
	if st, _, b := c.join(aSpace.Space, inv2, bTok); st != 200 {
		t.Fatalf("b joins: %d %s", st, b)
	}
	_, _, b = c.req("GET", "/v1/me", ``, bearer(bTok)...)
	var bb struct{ ID string }
	json.Unmarshal([]byte(b), &bb)

	// A bad invite makes no visitor.
	all, _ := c.store.VisitorCounts()
	for _, body := range []string{
		`{"space":"` + sp.Space + `","invite":"inv_` + strings.Repeat("a", 43) + `"}`,
		`{"space":"gone-cedar-pilot-mango-frost","invite":"` + inv + `"}`,
	} {
		if st, b, _ := c.register(body, nil); st != 404 || errCode(b) != "invite_invalid" {
			t.Fatalf("bad invite %s: %d %s", body, st, b)
		}
	}
	if after, _ := c.store.VisitorCounts(); after != all {
		t.Fatalf("visitors after bad invites: %d, was %d", after, all)
	}

	// The tree from the bottom: b <- a <- owner (code).
	st, b = c.admin("GET", "/visitors/"+bb.ID+"/tree")
	var tr struct{ Chain, Below []store.Enrolled }
	json.Unmarshal([]byte(b), &tr)
	if st != 200 || len(tr.Chain) != 3 || tr.Chain[0].By != a.ID || tr.Chain[1].By != owner || tr.Chain[1].Space != sp.Space ||
		tr.Chain[2].Via != store.ViaCode || tr.Chain[2].CodeLabel != "first" || len(tr.Below) != 0 {
		t.Fatalf("tree up: %d %s", st, b)
	}
	_, b = c.admin("GET", "/visitors/"+owner+"/tree")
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
