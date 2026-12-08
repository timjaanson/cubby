package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/timjaanson/cubby/internal/access"
	"github.com/timjaanson/cubby/internal/apierr"
	"github.com/timjaanson/cubby/internal/auth"
	"github.com/timjaanson/cubby/internal/names"
	"github.com/timjaanson/cubby/internal/store"
)

// The visitor's own things, none of them about a space: registering a key,
// /v1/me, devices, pairing codes and API keys.

const (
	maxDeviceLabel = 64
	maxPairingWait = 60 * time.Second
	apiKeyDefault  = 30 * 24 * time.Hour
)

// pairingWaits wakes status long-polls when a pairing code is used or
// cancelled.
type pairingWaits struct {
	mu sync.Mutex
	m  map[string]chan struct{}
}

func (w *pairingWaits) wait(id string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]chan struct{}{}
	}
	ch := w.m[id]
	if ch == nil {
		ch = make(chan struct{})
		w.m[id] = ch
	}
	return ch
}

func (w *pairingWaits) fire(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ch := w.m[id]; ch != nil {
		close(ch)
		delete(w.m, id)
	}
}

// registerVisitor is POST /v1/visitors: a new visitor whose first device is
// the key that signed the request. Registering a key again returns its
// visitor. {"space", "invite"} redeems an invite on the way in, and
// {"enroll"} uses an admin enrollment code; either makes the visitor a
// creator, who may create spaces. A known key may send {"enroll"} to become
// one.
func (s *Server) registerVisitor(c *reqCtx) error {
	if c.apiKey != nil {
		return apierr.APIKeyNotAllowed
	}
	var in struct {
		Label  string `json:"label"`
		Space  string `json:"space"`
		Invite string `json:"invite"`
		Enroll string `json:"enroll"`
	}
	if err := decodeBody(c, &in); err != nil {
		return err
	}
	label, err := deviceLabel(in.Label)
	if err != nil {
		return err
	}
	if in.Enroll != "" && (in.Invite != "" || in.Space != "") {
		return apierr.BadParam("enroll", "Send an invite (with its space) or an enrollment code, not both.")
	}
	if (in.Invite == "") != (in.Space == "") {
		return apierr.BadParam("invite", `An invite goes with its space: {"space": "...", "invite": "inv_..."}.`)
	}
	key, err := s.newKey(c)
	if err != nil {
		return err
	}
	known := s.store.DeviceVisitor(key.ID)
	if known == "" {
		if err := s.rate(s.lim.visitorsPerIP, c.ip, 1, "rate_limited"); err != nil {
			return err
		}
	}
	id := known
	switch {
	case in.Enroll != "":
		if !names.EnrollRe.MatchString(in.Enroll) {
			return s.missed(c, store.ErrEnrollCode)
		}
		if s.cfg.RateLimitsOn() {
			if ok, retry := s.lim.linkMissesPerIP.peek(c.ip, 1); !ok {
				return apierr.RateLimited("rate_limited", retry)
			}
		}
		if id, _, err = s.store.UseEnrollCode(key, label, in.Enroll); err != nil {
			if err == store.ErrEnrollCode {
				return s.missed(c, err)
			}
			return err
		}
	case known != "":
		// Known key: an invite is redeemed with POST /v1/{space}/join.
	case in.Invite != "":
		if s.cfg.RateLimitsOn() {
			if ok, retry := s.lim.misses.allowed(c.ip, in.Space); !ok {
				return apierr.RateLimited("miss_limit", retry)
			}
		}
		fail := func(err error) error {
			if s.cfg.RateLimitsOn() {
				s.lim.misses.charge(c.ip)
			}
			return err
		}
		if !names.ValidSpace(in.Space) || !names.InviteRe.MatchString(in.Invite) || !s.store.SpaceExists(in.Space) {
			return fail(apierr.InviteInvalid)
		}
		if id, _, err = s.store.NewVisitor(key, label); err != nil {
			return err
		}
		j, err := s.store.Redeem(in.Space, id, in.Invite)
		if err != nil {
			s.store.PurgeVisitor(id)
			if ae, ok := err.(*apierr.Error); ok && (ae.Code == apierr.InviteInvalid.Code || ae.Code == apierr.NoSpace.Code) {
				if ae.Code == apierr.NoSpace.Code {
					err = apierr.InviteInvalid
				}
				return fail(err)
			}
			return err
		}
		s.lim.misses.remember(c.ip, in.Space, s.lim.misses.now())
		if err := s.store.MakeCreator(id, j.By, in.Space, j.Invite); err != nil {
			return err
		}
	default:
		if id, _, err = s.store.NewVisitor(key, label); err != nil {
			return err
		}
	}
	c.visitor, c.device = id, key.ID
	status := 201
	if known != "" {
		status = 200
	}
	c.json(status, map[string]any{"id": id, "device": key.ID, "creator": s.canCreate(id)})
	return nil
}

// canCreate says whether a visitor may create spaces here.
func (s *Server) canCreate(id string) bool {
	return !s.cfg.CreatorsOnly() || s.store.IsCreator(id)
}

// missed charges a wrong enrollment code to the IP, as a wrong pairing
// code is.
func (s *Server) missed(c *reqCtx, err error) error {
	if s.cfg.RateLimitsOn() {
		s.lim.linkMissesPerIP.charge(c.ip, 1)
	}
	return err
}

// meRoute is /v1/me and what's under it. rest is the path after me.
func (s *Server) meRoute(c *reqCtx, rest []string) error {
	if c.apiKey != nil {
		return apierr.APIKeyNotAllowed
	}
	m := c.r.Method
	if len(rest) == 0 {
		if m != http.MethodGet && m != http.MethodHead {
			return methodErr("GET, HEAD")
		}
		if err := checkParams(c.r); err != nil {
			return err
		}
		id, err := c.needVisitor()
		if err != nil {
			return err
		}
		c.json(200, map[string]any{"id": id, "device": c.device, "creator": s.canCreate(id)})
		return nil
	}
	id, err := c.needVisitor()
	if err != nil {
		return err
	}
	switch {
	case rest[0] == "devices" && len(rest) == 1:
		switch m {
		case http.MethodGet, http.MethodHead:
			if err := checkParams(c.r); err != nil {
				return err
			}
			return s.listDevices(c)
		case http.MethodDelete:
			if err := checkParams(c.r, "others"); err != nil {
				return err
			}
			if c.r.URL.Query().Get("others") != "1" {
				return apierr.BadParam("others", "DELETE /v1/me/devices signs out every other device and needs ?others=1. To sign out one, DELETE /v1/me/devices/{id}.")
			}
			return s.signOutOthers(c)
		}
		return methodErr("GET, HEAD, DELETE")
	case rest[0] == "devices" && len(rest) == 2:
		dev := rest[1]
		if dev == "current" {
			dev = c.device
		} else if !names.ValidDeviceID(dev) {
			return &apierr.Error{Status: 404, Code: "not_found", Message: "A device ID is its key's JWK thumbprint, 43 characters. Or use current for this one."}
		}
		switch m {
		case http.MethodPatch:
			if err := checkParams(c.r); err != nil {
				return err
			}
			var in struct {
				Label *string `json:"label"`
			}
			if err := decodeBody(c, &in); err != nil {
				return err
			}
			if in.Label == nil {
				return apierr.BadParam("label", `PATCH takes {"label": "Work laptop"}.`)
			}
			label, err := deviceLabel(*in.Label)
			if err != nil {
				return err
			}
			if err := s.store.RenameDevice(id, dev, label); err != nil {
				return err
			}
			return s.listDevices(c)
		case http.MethodDelete:
			if err := checkParams(c.r); err != nil {
				return err
			}
			if err := s.store.RemoveDevice(id, dev); err != nil {
				return err
			}
			s.signOutLive([]string{dev})
			c.json(200, map[string]any{"removed": []string{dev}})
			return nil
		}
		return methodErr("PATCH, DELETE")
	case rest[0] == "pairing-codes" && len(rest) == 1:
		if m != http.MethodPost {
			return methodErr("POST")
		}
		if err := checkParams(c.r); err != nil {
			return err
		}
		return s.createPairing(c)
	case rest[0] == "pairing-codes" && len(rest) == 2:
		if !names.ValidPairingID(rest[1]) {
			return &apierr.Error{Status: 404, Code: "not_found", Message: "No such pairing code. Their IDs look like pc_x4k2m7q9; the code itself goes to POST /v1/pair."}
		}
		switch m {
		case http.MethodGet, http.MethodHead:
			if err := checkParams(c.r, "timeout"); err != nil {
				return err
			}
			return s.pairingStatus(c, rest[1])
		case http.MethodDelete:
			if err := checkParams(c.r); err != nil {
				return err
			}
			return s.cancelPairing(c, rest[1])
		}
		return methodErr("GET, HEAD, DELETE")
	case rest[0] == "api-keys" && len(rest) == 1:
		switch m {
		case http.MethodPost:
			if err := checkParams(c.r); err != nil {
				return err
			}
			return s.createAPIKey(c)
		case http.MethodGet, http.MethodHead:
			if err := checkParams(c.r); err != nil {
				return err
			}
			items, err := s.store.APIKeys(id)
			if err != nil {
				return err
			}
			c.json(200, map[string]any{"items": items})
			return nil
		}
		return methodErr("GET, HEAD, POST")
	case rest[0] == "api-keys" && len(rest) == 2:
		if m != http.MethodDelete {
			return methodErr("DELETE")
		}
		if err := checkParams(c.r); err != nil {
			return err
		}
		if !names.ValidAPIKeyID(rest[1]) {
			return &apierr.Error{Status: 404, Code: "not_found", Message: "This visitor has no API key with that ID. IDs look like ak_x4k2m7q9."}
		}
		if err := s.store.DeleteAPIKey(id, rest[1]); err != nil {
			return err
		}
		c.json(200, map[string]any{})
		return nil
	}
	return noRoute
}

func deviceLabel(l string) (string, error) {
	l = strings.TrimSpace(l)
	if !utf8.ValidString(l) || utf8.RuneCountInString(l) > maxDeviceLabel || strings.ContainsFunc(l, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", apierr.BadParam("label", "A label is up to 64 characters of plain text.")
	}
	return l, nil
}

func pairingJSON(l *store.Pairing) map[string]any {
	return map[string]any{"id": l.ID, "state": l.State, "created": l.Created, "expires": l.Expires, "ended": l.Ended, "device": l.Device}
}

func (s *Server) createPairing(c *reqCtx) error {
	var in struct {
		TTL json.RawMessage `json:"ttl"`
	}
	if err := decodeBody(c, &in); err != nil {
		return err
	}
	ttl := int64(store.PairingTTLDefault)
	if in.TTL != nil {
		d, err := access.TTL(in.TTL)
		ttl = d.Milliseconds()
		if err != nil || ttl < store.PairingTTLMin || ttl > store.PairingTTLMax {
			return apierr.BadParam("ttl", `ttl is 30 seconds to 1 hour ("30s" to "1h"). The default is 10 minutes.`)
		}
	}
	if err := s.rate(s.lim.linksPerVisitor, c.visitor, 1, "rate_limited"); err != nil {
		return err
	}
	l, code, err := s.store.CreatePairing(c.visitor, c.device, ttl)
	if err != nil {
		return err
	}
	out := pairingJSON(l)
	out["code"], out["display"] = code, names.DisplayPairingCode(code)
	c.json(201, out)
	return nil
}

func (s *Server) pairingStatus(c *reqCtx, pairingID string) error {
	if err := s.rate(s.lim.readsPerIP, c.ip, 1, "rate_limited"); err != nil {
		return err
	}
	var wait time.Duration
	if c.r.URL.Query().Has("timeout") {
		n, ok := parseUint(c.r.URL.Query().Get("timeout"))
		if !ok || n > int64(maxPairingWait/time.Second) {
			return apierr.BadParam("timeout", "timeout is 0 to 60 seconds.")
		}
		wait = time.Duration(n) * time.Second
	}
	ch := s.pairings.wait(pairingID) // before reading, so a change in between still wakes us
	l, err := s.store.GetPairing(c.visitor, pairingID)
	if err != nil {
		return err
	}
	if l == nil {
		return &apierr.Error{Status: 404, Code: "not_found", Message: "This visitor has no pairing code with that ID."}
	}
	if l.State == "open" && wait > 0 {
		if !s.watches.acquire(c.ip) {
			return apierr.RateLimited("too_many_watches", time.Second)
		}
		defer s.watches.release(c.ip)
		until := time.Until(time.UnixMilli(l.Expires))
		t := time.NewTimer(min(wait, until+10*time.Millisecond))
		defer t.Stop()
		select {
		case <-ch:
		case <-t.C:
		case <-c.r.Context().Done():
			return nil
		}
		if l, err = s.store.GetPairing(c.visitor, pairingID); err != nil {
			return err
		}
	}
	c.json(200, pairingJSON(l))
	return nil
}

func (s *Server) cancelPairing(c *reqCtx, pairingID string) error {
	l, err := s.store.CancelPairing(c.visitor, pairingID)
	if err != nil {
		return err
	}
	if l == nil {
		return &apierr.Error{Status: 404, Code: "not_found", Message: "This visitor has no pairing code with that ID."}
	}
	s.pairings.fire(pairingID)
	c.json(200, pairingJSON(l))
	return nil
}

// pair is POST /v1/pair: the device whose key signed the request becomes a
// device of the visitor that made the code, sent as {"code", "label"}. A
// new key comes in the token's jwk header; a key that already is a device
// leaves its old visitor.
func (s *Server) pair(c *reqCtx) error {
	if c.apiKey != nil {
		return apierr.APIKeyNotAllowed
	}
	var in struct {
		Code  string `json:"code"`
		Label string `json:"label"`
	}
	if err := decodeBody(c, &in); err != nil {
		return err
	}
	label, err := deviceLabel(in.Label)
	if err != nil {
		return err
	}
	var key *auth.Key
	if c.token != nil && c.token.JWK != nil {
		if key, err = s.newKey(c); err != nil {
			return err
		}
	} else if c.device != "" {
		if _, key, err = s.store.DeviceKey(c.device); err != nil {
			return err
		}
	}
	if key == nil {
		if c.tokErr != nil {
			return c.tokErr
		}
		return apierr.TokenError("missing_token", "Sign this request with the key to add: a token with the public key in its header as jwk.")
	}
	if s.cfg.RateLimitsOn() {
		if ok, retry := s.lim.linkMissesPerIP.peek(c.ip, 1); !ok {
			return apierr.RateLimited("rate_limited", retry)
		}
	}
	miss := func() error {
		if s.cfg.RateLimitsOn() {
			s.lim.linkMissesPerIP.charge(c.ip, 1)
		}
		return store.ErrPairingUnknown
	}
	code := names.NormalizePairingCode(in.Code)
	if code == "" {
		if strings.TrimSpace(in.Code) == "" {
			return apierr.BadParam("code", "Send the pairing code as {\"code\": \"...\"}.")
		}
		return miss()
	}
	r, err := s.store.Pair(code, label, key)
	if err == store.ErrPairingUnknown {
		return miss()
	}
	if err != nil && r == nil {
		return err
	}
	s.pairings.fire(r.PairingID)
	if r.Previous != "" {
		s.signOutLive([]string{r.Device})
	}
	c.visitor, c.device = r.Visitor, r.Device
	var prev any
	if r.Previous != "" {
		prev = r.Previous
	}
	c.json(201, map[string]any{"id": r.Visitor, "device": r.Device, "previous": prev, "deleted": r.Deleted})
	return nil
}

func (s *Server) listDevices(c *reqCtx) error {
	ds, err := s.store.Devices(c.visitor, c.device)
	if err != nil {
		return err
	}
	c.json(200, map[string]any{"id": c.visitor, "device": c.device, "items": ds})
	return nil
}

func (s *Server) signOutOthers(c *reqCtx) error {
	gone, err := s.store.RemoveOtherDevices(c.visitor, c.device)
	if err != nil {
		return err
	}
	s.signOutLive(gone)
	c.json(200, map[string]any{"removed": gone})
	return nil
}

// createAPIKey mints a static credential for one space. Its level defaults
// to all, or the minter's own if lower, as an invite's does; it can't be
// owner. It lasts 30 days unless asked otherwise; no end at all takes an
// explicit null.
func (s *Server) createAPIKey(c *reqCtx) error {
	var in struct {
		Space  string          `json:"space"`
		Label  string          `json:"label"`
		Access json.RawMessage `json:"access"`
		TTL    json.RawMessage `json:"ttl"`
	}
	if err := decodeBody(c, &in); err != nil {
		return err
	}
	if in.Space == "" {
		return apierr.BadParam("space", "An API key is for one space: give its name as space.")
	}
	if !names.ValidSpace(in.Space) {
		return apierr.InvalidSpace(names.SuggestFor(in.Space))
	}
	label, err := deviceLabel(in.Label)
	if err != nil {
		return err
	}
	ttl, set, err := ttlField(in.TTL, "ttl")
	if err != nil {
		return err
	}
	if !set {
		ttl = apiKeyDefault
	}
	untilPtr := expiresIn(ttl)
	rights, err := s.store.Rights(in.Space, c.visitor)
	if err != nil {
		return err
	}
	if rights == nil || !rights.Visible() {
		return apierr.NoSpace
	}
	level := min(access.All, rights.Level())
	if in.Access != nil {
		if level, err = access.ParseIn(in.Access, "access", access.Read, access.Post, access.All); err != nil {
			return apierr.BadParam("access", err.Error()+" An API key can't be owner.")
		}
	}
	if rights.Level() < level {
		return &apierr.Error{Status: 403, Code: "exceeds_rights", Message: "An API key can't do more than you can: your level in this space is " + rights.Level().String() + "."}
	}
	k, secret, err := s.store.CreateAPIKey(c.visitor, c.device, in.Space, label, level, untilPtr)
	if err != nil {
		return err
	}
	out := map[string]any{"id": k.ID, "key": secret, "label": k.Label, "space": k.Space, "access": k.Access, "expires": k.Until, "device": k.Device, "created": k.Created}
	if untilPtr == nil {
		out["warning"] = "This API key never expires. Anyone who sees it can use it until you delete it. A key with an end, or a token signed by a device, is safer."
	}
	c.json(201, out)
	return nil
}
