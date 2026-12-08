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

func creatorsOnly(c *config.Config) { c.Server.Create = config.CreateCreators }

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
	st, b := c.admin("POST", "/enroll?label=anna")
	var ec struct{ Code string }
	json.Unmarshal([]byte(b), &ec)
	if st != 200 || !strings.HasPrefix(ec.Code, "enr_") {
		c.t.Fatalf("enroll: %d %s", st, b)
	}
	return ec.Code
}

func TestOnlyCreatorsCreate(t *testing.T) {
	c := newTest(t, creatorsOnly)
	c.cfg.Server.RateLimits = new(bool)
	st, b, ownerTok := c.register(`{"enroll":"`+c.enrollCode()+`"}`, nil)
	if st != 201 || !strings.Contains(b, `"creator":true`) {
		t.Fatalf("register with code: %d %s", st, b)
	}
	poll := c.create(`{"prefix":"poll","anyone":"post"}`, ownerTok)

	// A guest registers freely and votes in the open space.
	st, b, guest := c.register(``, nil)
	var g struct{ ID string }
	json.Unmarshal([]byte(b), &g)
	if st != 201 || !strings.Contains(b, `"creator":false`) {
		t.Fatalf("guest register: %d %s", st, b)
	}
	if st, _, b := c.req("PUT", "/v1/"+poll.Space+"/by/me/vote", `"tacos"`, bearer(guest)...); st != 201 {
		t.Fatalf("guest vote: %d %s", st, b)
	}
	createErr := func(tok string) string {
		_, _, b := c.req("POST", "/v1/spaces", ``, bearer(tok)...)
		return errCode(b)
	}
	if e := createErr(guest); e != "create_not_allowed" {
		t.Fatalf("guest create: %s", e)
	}
	// Redeeming an invite, even an owner invite, gives levels, not this.
	_, inv := c.mint(poll.Space, ownerTok, `{"access":"owner"}`)
	if st, _, b := c.join(poll.Space, inv, guest); st != 200 {
		t.Fatalf("join: %d %s", st, b)
	}
	if e := createErr(guest); e != "create_not_allowed" {
		t.Fatalf("invited create: %s", e)
	}
	// The operator grants and takes it back; the space stays theirs.
	if st, b := c.admin("PUT", "/visitors/"+g.ID+"/creator?note=friend"); st != 200 {
		t.Fatalf("creator add: %d %s", st, b)
	}
	own := c.create(``, guest)
	if _, _, b := c.req("GET", "/v1/me", ``, bearer(guest)...); !strings.Contains(b, `"creator":true`) {
		t.Fatalf("me: %s", b)
	}
	_, b = c.admin("GET", "/visitors")
	var rows []store.VisitorRow
	json.Unmarshal([]byte(b), &rows)
	if len(rows) != 2 || !rows[0].Creator || !rows[1].Creator {
		t.Fatalf("visitors: %s", b)
	}
	for _, r := range rows {
		if r.ID == g.ID && (r.CreatorNote != "friend" || r.Owns != 2 || r.Devices != 1) {
			t.Fatalf("guest row: %+v", r)
		}
		if r.ID != g.ID && !strings.HasPrefix(r.CreatorNote, "code ec_") {
			t.Fatalf("owner row: %+v", r)
		}
	}
	if st, _ := c.admin("DELETE", "/visitors/"+g.ID+"/creator"); st != 200 {
		t.Fatal("creator rm")
	}
	if e := createErr(guest); e != "create_not_allowed" {
		t.Fatalf("after rm: %s", e)
	}
	if st, _, _ := c.req("GET", "/v1/"+own.Space, ``, bearer(guest)...); st != 200 {
		t.Fatal("their space went with the flag")
	}
	if st, b := c.admin("PUT", "/visitors/u_aaaaaaaaaaaaaaaa/creator"); st != 404 || errCode(b) != "no_visitor" {
		t.Fatalf("unknown visitor: %d %s", st, b)
	}
	// Purge removes a visitor and closes their tokens.
	if st, _ := c.admin("DELETE", "/visitors/"+g.ID); st != 200 {
		t.Fatal("purge")
	}
	if st, _, _ := c.req("GET", "/v1/me", ``, bearer(guest)...); st != 401 {
		t.Fatalf("purged visitor's token still works: %d", st)
	}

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
	if st, b, _ := c.register(`{"space":"x","invite":"inv_x"}`, nil); st != 400 || errCode(b) != "invalid_parameter" {
		t.Fatalf("invite on register: %d %s", st, b)
	}
}
