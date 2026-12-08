package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func (c *client) siteCmd(f *flags) error {
	if len(f.args) < 2 {
		return usageCli("site deploy|info|rm <space> ...")
	}
	sub := f.args[0]
	space, err := spaceArg(f.args[1])
	if err != nil {
		return err
	}
	base := "/v1/" + space + "/site"
	switch sub {
	case "deploy":
		if len(f.args) != 3 {
			return usageCli("site deploy takes a space and a directory (or a .tar/.tar.gz file)")
		}
		body, files, err := siteArchive(f.args[2])
		if err != nil {
			return &cliError{code: 5, err: "bad_archive", msg: err.Error()}
		}
		if files == 0 {
			return &cliError{code: 5, err: "bad_archive", msg: f.args[2] + " has no files to publish (dotfiles are left out)"}
		}
		resp, rb, err := c.do("PUT", base, body, reqOpts{needToken: true})
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			return apiErrFrom(resp, rb)
		}
		var out struct {
			URL   string `json:"url"`
			Files int    `json:"files"`
			Bytes int64  `json:"bytes"`
		}
		json.Unmarshal(rb, &out)
		fmt.Fprintf(os.Stderr, "%d files, %s\n", out.Files, humanBytes(out.Bytes))
		fmt.Println(out.URL)
		return nil
	case "info":
		if len(f.args) != 2 {
			return usageCli("site info takes a space")
		}
		var out map[string]any
		if err := c.call("GET", base, nil, 200, &out); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	case "rm":
		if len(f.args) != 2 {
			return usageCli("site rm takes a space")
		}
		var out struct{ Removed bool }
		if err := c.call("DELETE", base, nil, 200, &out); err != nil {
			return err
		}
		if !out.Removed {
			fmt.Fprintln(os.Stderr, "no site to remove")
		}
		return nil
	}
	return usageCli("site deploy|info|rm <space> ...")
}

// siteArchive packs a directory as tar.gz, leaving out dotfiles and dot
// directories, which the server wouldn't serve. A file is sent as it is:
// a tar or tar.gz someone made already.
func siteArchive(src string) (body []byte, files int, err error) {
	st, err := os.Stat(src)
	if err != nil {
		return nil, 0, err
	}
	if !st.IsDir() {
		b, err := os.ReadFile(src)
		return b, 1, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Stat(p) // follows links: a linked file is sent as a file
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		switch {
		case info.IsDir():
			if d.Type()&fs.ModeSymlink != 0 {
				return fmt.Errorf("%s links to a directory; copy it in instead", name)
			}
			return tw.WriteHeader(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: info.ModTime()})
		case !info.Mode().IsRegular():
			return nil
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
			return err
		}
		fh, err := os.Open(p)
		if err != nil {
			return err
		}
		defer fh.Close()
		if _, err := io.CopyN(tw, fh, info.Size()); err != nil {
			return err
		}
		files++
		return nil
	})
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gz.Close()
	}
	return buf.Bytes(), files, err
}
