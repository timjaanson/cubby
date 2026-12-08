package server

// Static sites: GET /s/{space}/{path} serves a space's deployed files the
// way a plain web server serves a folder. PUT /v1/{space}/site deploys,
// GET reads what's deployed, DELETE takes it down.

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/timjaanson/cubby/internal/access"
	"github.com/timjaanson/cubby/internal/apierr"
	"github.com/timjaanson/cubby/internal/names"
	"github.com/timjaanson/cubby/internal/store"
)

var (
	sitesOff = &apierr.Error{Status: 404, Code: "sites_off", Message: "This server doesn't serve sites."}
	noSite   = &apierr.Error{Status: 404, Code: "no_site", Message: "This space has no site. Its owners deploy one with PUT /v1/{space}/site or cubby site deploy."}
	// notCreator is deploying as an owner the operator didn't make a creator.
	notCreator = &apierr.Error{Status: 403, Code: "create_not_allowed",
		Message: "On this server only people who may start spaces publish sites. Ask the server's operator."}
)

func (s *Server) siteURL(r *http.Request, space string) string {
	return s.origin(r) + "/s/" + space + "/"
}

func (s *Server) siteJSON(r *http.Request, space string, site *store.Site) map[string]any {
	return map[string]any{"url": s.siteURL(r, space), "files": site.Files, "bytes": site.Bytes, "deployed": site.Deployed, "by": site.By}
}

// siteRoute is /v1/{space}/site.
func (s *Server) siteRoute(c *reqCtx, space string, rights *access.Rights) error {
	if !s.cfg.Server.Sites {
		return sitesOff
	}
	if err := checkParams(c.r); err != nil {
		return err
	}
	switch c.r.Method {
	case http.MethodGet, http.MethodHead:
		if err := s.rate(s.lim.readsPerIP, c.ip, 1, "rate_limited"); err != nil {
			return err
		}
		site := s.store.Site(space)
		if site == nil {
			return noSite
		}
		c.json(200, s.siteJSON(c.r, space, site))
		return nil
	case http.MethodPut, http.MethodDelete:
	default:
		return methodErr("GET, HEAD, PUT, DELETE")
	}
	id, err := c.needVisitor()
	if err != nil {
		return err
	}
	if !rights.Owner() {
		return apierr.OwnerOnly
	}
	if c.r.Method == http.MethodDelete {
		removed, err := s.store.RemoveSite(space)
		if err != nil {
			return err
		}
		c.json(200, map[string]any{"removed": removed})
		return nil
	}
	if !s.canCreate(id) {
		return notCreator
	}
	if err := s.rate(s.lim.writesPerVisitor, id, 1, "rate_limited"); err != nil {
		return err
	}
	if err := s.rate(s.lim.writesPerIP, c.ip, 1, "rate_limited"); err != nil {
		return err
	}
	max := int64(s.cfg.Limits.MaxSiteBytes)
	if c.r.ContentLength > max {
		return store.SiteTooLarge("bytes", max)
	}
	site, err := s.store.DeploySite(space, id, &capped{r: c.r.Body, left: max, max: max}, max, s.cfg.Limits.MaxSiteFiles)
	if err != nil {
		return err
	}
	c.json(200, s.siteJSON(c.r, space, site))
	return nil
}

// capped reads at most left bytes of a body, then fails with site_too_large.
type capped struct {
	r    io.Reader
	left int64
	max  int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		if n, _ := c.r.Read(one[:]); n > 0 {
			return 0, store.SiteTooLarge("bytes", c.max)
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// serveSite answers everything under /s/. Like a folder behind nginx: a
// path is a file, a directory is its index.html, /dir redirects to /dir/,
// and there are no listings, dotfiles or rewrites. A missing file is the
// site's own 404.html when it has one.
func (s *Server) serveSite(w http.ResponseWriter, r *http.Request) {
	notFound := func() { http.Error(w, "404 page not found", http.StatusNotFound) }
	if !s.cfg.Server.Sites {
		notFound()
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "405 method not allowed", http.StatusMethodNotAllowed)
		return
	}
	space, rest, slash := strings.Cut(strings.TrimPrefix(r.URL.Path, "/s/"), "/")
	if !names.ValidSpace(space) {
		notFound()
		return
	}
	site := s.store.Site(space)
	if site == nil {
		notFound()
		return
	}
	s.store.TouchActive(space)
	if !slash {
		redirectSlash(w, r)
		return
	}
	// Only clean paths: no //, /./, /../ or dot segments.
	p := "/" + rest
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	if clean != p || strings.Contains(p, "/.") {
		s.siteNotFound(w, r, space, site)
		return
	}
	root, err := os.OpenRoot(s.store.SiteRoot(space, site))
	if err != nil {
		notFound()
		return
	}
	defer root.Close()
	name := strings.Trim(rest, "/")
	if name == "" {
		name = "."
	}
	f, err := root.Open(name)
	if err != nil {
		s.siteNotFoundIn(w, r, root, site)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		s.siteNotFoundIn(w, r, root, site)
		return
	}
	if st.IsDir() {
		if !strings.HasSuffix(p, "/") {
			redirectSlash(w, r)
			return
		}
		f.Close()
		if f, err = root.Open(path.Join(name, "index.html")); err != nil {
			s.siteNotFoundIn(w, r, root, site)
			return
		}
		defer f.Close()
		if st, err = f.Stat(); err != nil || st.IsDir() {
			s.siteNotFoundIn(w, r, root, site)
			return
		}
		name = path.Join(name, "index.html")
	} else if strings.HasSuffix(p, "/") {
		s.siteNotFoundIn(w, r, root, site)
		return
	}
	siteHeaders(w, site, name)
	http.ServeContent(w, r, name, time.UnixMilli(site.Deployed), f)
}

func siteHeaders(w http.ResponseWriter, site *store.Site, name string) {
	h := w.Header()
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("ETag", `"`+site.Dir+`"`)
}

func redirectSlash(w http.ResponseWriter, r *http.Request) {
	u := url.URL{Path: r.URL.Path + "/", RawQuery: r.URL.RawQuery}
	http.Redirect(w, r, u.String(), http.StatusMovedPermanently)
}

func (s *Server) siteNotFound(w http.ResponseWriter, r *http.Request, space string, site *store.Site) {
	root, err := os.OpenRoot(s.store.SiteRoot(space, site))
	if err != nil {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return
	}
	defer root.Close()
	s.siteNotFoundIn(w, r, root, site)
}

// siteNotFoundIn answers 404 with the site's 404.html, or plain text.
func (s *Server) siteNotFoundIn(w http.ResponseWriter, r *http.Request, root *os.Root, site *store.Site) {
	f, err := root.Open("404.html")
	if err != nil {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.IsDir() {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		io.Copy(w, f)
	}
}
