package store

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/timjaanson/cubby/internal/apierr"
	"github.com/timjaanson/cubby/internal/names"
)

// Sites are static files an owner deployed for a space, served under
// /s/{space}/. Each deploy unpacks into a directory of its own under
// {data}/sites/{space}/, and the space file's meta row "site" names the
// current one. Swapping a deploy in is that one write, so readers never see
// half of one. The files are not keys: no versions, watches or TTL.

// Site is a space's current deploy.
type Site struct {
	Dir      string `json:"dir"` // directory under sites/{space}/
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
	Deployed int64  `json:"deployed"` // ms
	By       string `json:"by"`       // the visitor who deployed it
}

func (s *Store) siteDir(space string) string {
	if !names.ValidSpace(space) {
		panic("cubby: unchecked space name " + space)
	}
	return filepath.Join(s.dir, "sites", space)
}

// Site is the space's current deploy, or nil.
func (s *Store) Site(space string) *Site {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats[space]
	if st == nil || st.site == nil {
		return nil
	}
	cp := *st.site
	return &cp
}

// SiteRoot is the directory holding a deploy's files.
func (s *Store) SiteRoot(space string, site *Site) string {
	return filepath.Join(s.siteDir(space), site.Dir)
}

// TouchActive marks a space active for a read that doesn't open its file,
// like serving a site file. It opens the file at most once an hour.
func (s *Store) TouchActive(space string) {
	s.mu.Lock()
	st := s.stats[space]
	stale := st != nil && nowS()-st.lastActive >= 3600
	s.mu.Unlock()
	if stale {
		s.Touch(space)
	}
}

// DeploySite unpacks a tar or tar.gz archive as the space's new site and
// swaps it in. The previous deploy's files are removed.
func (s *Store) DeploySite(space, by string, archive io.Reader, maxBytes int64, maxFiles int) (*Site, error) {
	if !s.SpaceExists(space) {
		return nil, apierr.NoSpace
	}
	base := s.siteDir(space)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(base, "d")
	if err != nil {
		return nil, err
	}
	files, bytes, err := unpackSite(dir, archive, maxBytes, maxFiles)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	site := &Site{Dir: filepath.Base(dir), Files: files, Bytes: bytes, Deployed: NowMs(), By: by}
	old, err := s.setSite(space, site)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if old != nil {
		os.RemoveAll(filepath.Join(base, old.Dir))
	}
	return site, nil
}

// RemoveSite takes the space's site down. It reports whether there was one.
func (s *Store) RemoveSite(space string) (bool, error) {
	old, err := s.setSite(space, nil)
	if err != nil || old == nil {
		return false, err
	}
	os.RemoveAll(filepath.Join(s.siteDir(space), old.Dir))
	os.Remove(s.siteDir(space)) // only if nothing else is in it
	return true, nil
}

// setSite writes the space's current deploy, nil for none, and returns the
// one it replaced.
func (s *Store) setSite(space string, site *Site) (*Site, error) {
	sp, err := s.Acquire(space)
	if err != nil {
		return nil, err
	}
	if sp == nil {
		return nil, apierr.NoSpace
	}
	defer s.Release(sp)
	sp.wmu.Lock()
	defer sp.wmu.Unlock()
	if site == nil {
		_, err = sp.db.Exec(`DELETE FROM meta WHERE k = 'site'`)
	} else {
		b, _ := json.Marshal(site)
		err = setMeta(sp.db, "site", string(b))
	}
	if err != nil {
		return nil, err
	}
	now := nowS()
	s.mu.Lock()
	var old *Site
	if st := s.stats[space]; st != nil {
		old, st.site = st.site, site
		st.lastActive = now
	}
	s.mu.Unlock()
	if setMeta(sp.db, "last_active_at", now) == nil {
		sp.metaActive = now
	}
	return old, nil
}

func decodeSite(v any) *Site {
	str, _ := v.(string)
	var site Site
	if json.Unmarshal([]byte(str), &site) != nil || site.Dir == "" || strings.ContainsAny(site.Dir, `/\`) || site.Dir == ".." {
		return nil
	}
	return &site
}

// sweepSites removes what no current deploy uses: directories of spaces
// that are gone, and deploys that failed or were replaced but not removed.
// A directory younger than an hour may be a deploy still unpacking.
func (s *Store) sweepSites() {
	base := filepath.Join(s.dir, "sites")
	spaces, err := os.ReadDir(base)
	if err != nil {
		return
	}
	cut := time.Now().Add(-time.Hour)
	for _, e := range spaces {
		p := filepath.Join(base, e.Name())
		if !e.IsDir() || !names.ValidSpace(e.Name()) || !s.SpaceExists(e.Name()) {
			os.RemoveAll(p)
			continue
		}
		cur := s.Site(e.Name())
		deploys, _ := os.ReadDir(p)
		for _, d := range deploys {
			if cur != nil && d.Name() == cur.Dir {
				continue
			}
			if info, err := d.Info(); err == nil && info.ModTime().Before(cut) {
				os.RemoveAll(filepath.Join(p, d.Name()))
			}
		}
		os.Remove(p) // only if empty
	}
}

func badArchive(msg string) error {
	return &apierr.Error{Status: 400, Code: "bad_archive", Message: msg}
}

// SiteTooLarge is a deploy over a site limit: what is "bytes" or "files".
func SiteTooLarge(what string, limit int64) error {
	msg := fmt.Sprintf("A site is at most %d bytes.", limit)
	if what == "files" {
		msg = fmt.Sprintf("A site has at most %d files.", limit)
	}
	return &apierr.Error{Status: 413, Code: "site_too_large", Message: msg, Extra: map[string]any{"limit": limit, "what": what}}
}

// sitePath turns an archive entry name into a path inside the site. skip
// is true for the root and for dotfiles and anything under a dot
// directory, which are left out: they'd never be served.
func sitePath(name string) (p string, skip bool, err error) {
	if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
		return "", false, badArchive(fmt.Sprintf("%q: paths in the archive are relative, with forward slashes.", name))
	}
	for strings.HasPrefix(name, "./") {
		name = name[2:]
	}
	name = strings.TrimSuffix(name, "/")
	if name == "" || name == "." {
		return "", true, nil
	}
	for _, seg := range strings.Split(name, "/") {
		switch {
		case seg == "" || seg == "..":
			return "", false, badArchive(fmt.Sprintf("%q: no empty or .. parts in archive paths.", name))
		case strings.HasPrefix(seg, "."):
			return "", true, nil
		}
	}
	return name, false, nil
}

func unpackSite(dir string, archive io.Reader, maxBytes int64, maxFiles int) (files int, total int64, err error) {
	br := bufio.NewReader(archive)
	var r io.Reader = br
	if head, _ := br.Peek(2); len(head) == 2 && head[0] == 0x1f && head[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return 0, 0, passOn(err, "Not a readable gzip stream.")
		}
		r = gz
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	tr := tar.NewReader(r)
	for entries := 0; ; entries++ {
		h, err := tr.Next()
		if err == io.EOF {
			if entries == 0 {
				return 0, 0, badArchive("The archive is empty. Send a tar or tar.gz of the site's files.")
			}
			return files, total, nil
		}
		if err != nil {
			return 0, 0, passOn(err, "Not a tar or tar.gz archive.")
		}
		p, skip, err := sitePath(h.Name)
		if err != nil {
			return 0, 0, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if !skip {
				if err := root.MkdirAll(p, 0o700); err != nil {
					return 0, 0, badArchive(fmt.Sprintf("%q: %v", h.Name, err))
				}
			}
		case tar.TypeReg, '\x00':
			if skip {
				continue
			}
			if files++; files > maxFiles {
				return 0, 0, SiteTooLarge("files", int64(maxFiles))
			}
			if total += h.Size; total > maxBytes {
				return 0, 0, SiteTooLarge("bytes", maxBytes)
			}
			if d := path.Dir(p); d != "." {
				if err := root.MkdirAll(d, 0o700); err != nil {
					return 0, 0, badArchive(fmt.Sprintf("%q: %v", h.Name, err))
				}
			}
			f, err := root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
			if err != nil {
				return 0, 0, badArchive(fmt.Sprintf("%q: %v", h.Name, err))
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return 0, 0, passOn(err, "The archive ends early.")
			}
		case tar.TypeXGlobalHeader:
		default:
			if skip {
				continue
			}
			return 0, 0, badArchive(fmt.Sprintf("%q: a site holds only files and directories, no links or devices.", h.Name))
		}
	}
}

// passOn keeps an API error from the reader (the body was over the limit)
// and turns anything else into bad_archive.
func passOn(err error, msg string) error {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae
	}
	return badArchive(msg)
}
