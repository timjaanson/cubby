package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A real invite that ended says why; an unknown one doesn't.
func TestInviteReason(t *testing.T) {
	c := newTest(t)
	c.cfg.Server.RateLimits = new(bool)
	own := c.create(`{"prefix":"family"}`, "")
	sp := "/v1/" + own.Space
	o := bearer(own.Token)
	mint := func(body string) (id, inv string) {
		t.Helper()
		s, _, b := c.req("POST", sp+"/invites", body, o...)
		var m struct{ ID, Invite string }
		json.Unmarshal([]byte(b), &m)
		if s != 201 {
			t.Fatalf("mint %s: %d %s", body, s, b)
		}
		return m.ID, m.Invite
	}
	reason := func(inv string) string {
		t.Helper()
		s, _, b := c.join(own.Space, inv, "")
		var e struct{ Error, Reason string }
		json.Unmarshal([]byte(b), &e)
		if s != 404 || e.Error != "invite_invalid" {
			t.Fatalf("join: %d %s", s, b)
		}
		return e.Reason
	}

	_, once := mint(`{"uses":1}`)
	if s, _, b := c.join(own.Space, once, ""); s != 200 {
		t.Fatalf("first use: %d %s", s, b)
	}
	if r := reason(once); r != "used_up" {
		t.Errorf("used up: %q", r)
	}
	if _, _, b := c.join(own.Space, once, ""); !strings.Contains(b, "used up") {
		t.Errorf("used up message: %s", b)
	}
	// A deleted invite is gone, so it's unknown. One whose minter was
	// removed is revoked.
	id, del := mint(``)
	c.req("DELETE", sp+"/invites/"+id, "", o...)
	if r := reason(del); r != "" {
		t.Errorf("deleted: %q", r)
	}
	_, forAnna := mint(``)
	_, anna, _ := c.join(own.Space, forAnna, "")
	s, _, b := c.req("POST", sp+"/invites", ``, bearer(anna)...)
	var m struct{ Invite string }
	json.Unmarshal([]byte(b), &m)
	if s != 201 {
		t.Fatalf("anna mints: %d %s", s, b)
	}
	_, _, b = c.req("GET", sp, "", bearer(anna)...)
	var a struct{ ID string }
	json.Unmarshal([]byte(b), &a)
	c.req("DELETE", sp+"/members/"+a.ID, "", o...)
	if r := reason(m.Invite); r != "revoked" {
		t.Errorf("revoked: %q", r)
	}
	_, short := mint(`{"ttl":"1s"}`)
	time.Sleep(1100 * time.Millisecond)
	if r := reason(short); r != "expired" {
		t.Errorf("expired: %q", r)
	}
	// Unknown invites and missing spaces stay bare.
	for _, sp := range []string{own.Space, "gone-cedar-pilot-mango-frost"} {
		if _, _, b := c.join(sp, "inv_"+strings.Repeat("a", 43), ""); strings.Contains(b, "reason") {
			t.Errorf("unknown invite in %s has a reason: %s", sp, b)
		}
	}
}
