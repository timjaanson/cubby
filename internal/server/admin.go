package server

// Admin commands are requests to the running server over a Unix socket in
// the data directory. The server does the work, exactly as for a client
// request, so watchers see deletions and nothing touches files behind its back.
// Only the server's OS user can open the socket, and that's the whole access
// check. There is no admin route over TCP.

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/timjaanson/cubby/internal/access"

	"github.com/timjaanson/cubby/internal/apierr"
	"github.com/timjaanson/cubby/internal/config"
	"github.com/timjaanson/cubby/internal/names"
	"github.com/timjaanson/cubby/internal/store"
	"github.com/timjaanson/cubby/internal/version"
)

type AdminStats struct {
	DataDir    string           `json:"dataDir"`
	Version    string           `json:"version"`
	Spaces     int              `json:"spaces"`
	MaxSpaces  int              `json:"maxSpaces"`
	Keys       int              `json:"keys"`
	Bytes      int64            `json:"bytes"`
	MaxBytes   int64            `json:"maxBytes"`
	Visitors   int              `json:"visitors"`
	Storing    int              `json:"storing"`
	Watches    int              `json:"watches"`
	Largest    []store.SpaceRow `json:"largest"`
	StartedAgo string           `json:"uptime"`
}

func (s *Server) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	fail := func(w http.ResponseWriter, r *http.Request, err error) {
		(&reqCtx{w: w, r: r}).fail(err)
	}
	ok := func(w http.ResponseWriter, r *http.Request, v any) {
		(&reqCtx{w: w, r: r}).json(200, v)
	}
	space := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		name := r.PathValue("space")
		if !names.ValidSpace(name) {
			fail(w, r, &apierr.Error{Status: 400, Code: "invalid_space", Message: name + " isn't a valid space name."})
			return "", false
		}
		return name, true
	}

	mux.HandleFunc("GET /spaces", func(w http.ResponseWriter, r *http.Request) {
		ok(w, r, s.store.Spaces())
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		rows := s.store.Spaces()
		st := AdminStats{DataDir: s.cfg.Server.DataDir, Version: version.Version, Spaces: len(rows), MaxSpaces: s.cfg.Limits.MaxSpaces,
			MaxBytes: int64(s.cfg.Limits.MaxTotalBytes), StartedAgo: time.Since(version.BuildTime).Round(time.Second).String()}
		for _, row := range rows {
			st.Keys += row.Keys
			st.Bytes += row.Bytes
		}
		st.Visitors, st.Storing = s.store.VisitorCounts()
		s.watches.mu.Lock()
		st.Watches = s.watches.total
		s.watches.mu.Unlock()
		sort.Slice(rows, func(i, j int) bool { return rows[i].Bytes > rows[j].Bytes })
		st.Largest = rows[:min(5, len(rows))]
		ok(w, r, st)
	})
	mux.HandleFunc("GET /spaces/{space}/export", func(w http.ResponseWriter, r *http.Request) {
		name, good := space(w, r)
		if !good {
			return
		}
		if !s.store.SpaceExists(name) {
			fail(w, r, apierr.NoSpace)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		err := s.store.Export(name, func(e store.Entry) error {
			area := adminArea(e.Area)
			it := toItem(e)
			line := map[string]any{"area": area, "key": e.Key, "value": it.Value, "version": e.Version, "writer": e.Writer}
			line["t"] = e.T
			if e.Expires > 0 {
				line["expires"] = e.Expires
			}
			if e.Series {
				line["series"], line["t"] = true, e.T
			}
			return enc.Encode(line)
		}, func(p store.Point) error {
			line := map[string]any{"area": adminArea(p.Area), "key": p.Key, "t": p.T, "value": jsonValue(p.Value, p.IsJSON)}
			if p.Expires > 0 {
				line["expires"] = p.Expires
			}
			return enc.Encode(line)
		})
		if err != nil {
			log.Printf("admin export %s: %v", name, err)
		}
	})
	mux.HandleFunc("DELETE /spaces/{space}", func(w http.ResponseWriter, r *http.Request) {
		name, good := space(w, r)
		if !good {
			return
		}
		if err := s.store.DeleteSpace(name); err != nil {
			fail(w, r, err)
			return
		}
		ok(w, r, map[string]any{"deleted": name})
	})
	// Make a visitor an owner, for a space whose owners lost every device.
	mux.HandleFunc("PUT /spaces/{space}/owners/{visitor}", func(w http.ResponseWriter, r *http.Request) {
		name, good := space(w, r)
		if !good {
			return
		}
		m, err := s.store.SetMember(name, r.PathValue("visitor"), "admin", access.Owner, nil)
		if err != nil {
			fail(w, r, err)
			return
		}
		ok(w, r, map[string]any{"space": name, "owner": m.ID})
	})
	// A one-use code that makes one visitor a creator: ?ttl= (default 7
	// days, at most 400) and ?label=.
	mux.HandleFunc("POST /enroll", func(w http.ResponseWriter, r *http.Request) {
		ttl := 7 * 24 * time.Hour
		if v := r.URL.Query().Get("ttl"); v != "" {
			d, err := config.ParseDuration(v)
			if err != nil || d < time.Minute || d > 400*24*time.Hour {
				fail(w, r, apierr.BadParam("ttl", "ttl is a duration from 1m to 400d, like 30m, 12h or 14d."))
				return
			}
			ttl = d
		}
		label := r.URL.Query().Get("label")
		if len(label) > 64 {
			fail(w, r, apierr.BadParam("label", "A label is at most 64 bytes."))
			return
		}
		ec, code, err := s.store.CreateEnrollCode(label, ttl.Milliseconds())
		if err != nil {
			fail(w, r, err)
			return
		}
		ok(w, r, map[string]any{"id": ec.ID, "code": code, "label": ec.Label, "expires": ec.Expires, "server": s.cfg.Server.PublicURL})
	})
	// Every visitor, creators first.
	mux.HandleFunc("GET /visitors", func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.store.Visitors()
		if err != nil {
			fail(w, r, err)
			return
		}
		ok(w, r, rows)
	})
	// Let a visitor create spaces (?note=), or stop them.
	mux.HandleFunc("PUT /visitors/{visitor}/creator", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("visitor")
		note := r.URL.Query().Get("note")
		if len(note) > 64 {
			fail(w, r, apierr.BadParam("note", "A note is at most 64 bytes."))
			return
		}
		if note == "" {
			note = "admin"
		}
		if err := s.store.SetCreator(id, true, note); err != nil {
			fail(w, r, err)
			return
		}
		ok(w, r, map[string]any{"id": id, "creator": true})
	})
	mux.HandleFunc("DELETE /visitors/{visitor}/creator", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("visitor")
		if err := s.store.SetCreator(id, false, ""); err != nil {
			fail(w, r, err)
			return
		}
		ok(w, r, map[string]any{"id": id, "creator": false})
	})
	// Delete a visitor with everything they had, as expiry does.
	mux.HandleFunc("DELETE /visitors/{visitor}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("visitor")
		if !s.store.VisitorExists(id) {
			fail(w, r, store.ErrNoVisitor(id))
			return
		}
		var devs []string
		if ds, err := s.store.Devices(id, ""); err == nil {
			for _, d := range ds {
				devs = append(devs, d.ID)
			}
		}
		if err := s.store.PurgeVisitor(id); err != nil {
			fail(w, r, err)
			return
		}
		s.signOutLive(devs)
		ok(w, r, map[string]any{"deleted": id})
	})
	mux.HandleFunc("POST /cleanup", func(w http.ResponseWriter, r *http.Request) {
		rep, err := s.Cleanup()
		if err != nil {
			fail(w, r, err)
			return
		}
		ok(w, r, rep)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fail(w, r, &apierr.Error{Status: 404, Code: "not_found", Message: "No such admin command."})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		mux.ServeHTTP(sw, r)
		if s.log != nil {
			s.log.Printf("admin %s %s %d %s", r.Method, r.URL.Path, sw.status, time.Since(start).Round(time.Millisecond))
		}
	})
}

// adminArea turns a stored area into the form used in exports.
func adminArea(a string) string {
	switch {
	case strings.HasPrefix(a, "b:"):
		return "by/" + a[2:]
	}
	if r, from, ok := store.SplitTo(a); ok {
		return "to/" + r + " from " + from
	}
	return "shared"
}

func AdminSocketPath(dataDir string) string { return filepath.Join(dataDir, "admin.sock") }

// Unix socket paths are limited to about 104 bytes, which a deep data
// directory can exceed. Both sides change into the data directory and use the
// short relative name, so the length of the full path never matters.
const AdminSocketName = "admin.sock"

// listenAdmin opens the admin socket. It refuses if another server is
// already using the data directory.
func ListenAdmin(dataDir string) (net.Listener, error) {
	if err := os.Chdir(dataDir); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", AdminSocketName, time.Second); err == nil {
		c.Close()
		return nil, fmt.Errorf("another cubby server is already using %s", dataDir)
	}
	os.Remove(AdminSocketName) // stale, from a server that didn't shut down cleanly
	ln, err := net.Listen("unix", AdminSocketName)
	if err != nil {
		return nil, fmt.Errorf("admin socket in %s: %w", dataDir, err)
	}
	if err := os.Chmod(AdminSocketName, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}
