package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/timjaanson/cubby/internal/config"
	"github.com/timjaanson/cubby/internal/server"
	"github.com/timjaanson/cubby/internal/store"
)

const adminUsage = `cubby admin <command> [--data DIR]

  spaces            list spaces with size, keys and last activity
  export <space>    dump every key, then every series point, as JSON lines
  delete <space>    delete a space and its file
  owner <space> <visitor>
                    make a visitor an owner, for a space whose owners lost every device
  visitors [--creators]
                    every visitor: creator since, spaces owned, devices, last seen, note
  creator add <visitor> [--label NOTE] | creator rm <visitor>
                    let a visitor create spaces, or stop them (their spaces stay)
  enroll [--ttl D] [--label L]
                    a one-use code that makes whoever uses it a creator (7 days unless --ttl)
  purge <visitor>   delete a visitor with their devices, data and memberships
  stats             totals, visitors and the largest spaces
  cleanup           run the hourly cleanup now

Talks to the running server through admin.sock in its data directory, so run
it on the server machine as the same user. Pass --data if the server uses a
non-default data directory.
`

func cmdAdmin(args []string) int {
	f, err := parseFlags(args, []string{"data", "ttl", "label"}, []string{"json", "creators"})
	if err != nil {
		return usageErr(err)
	}
	if len(f.args) == 0 {
		fmt.Print(adminUsage)
		return 64
	}
	dataDir, err := config.FindDataDir(f.str("data"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "cubby: server_not_running:", err)
		return 6
	}
	sock := server.AdminSocketPath(dataDir)
	if err := os.Chdir(dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "cubby: server_not_running: can't open %s: %v\n", dataDir, err)
		return 6
	}
	hc := &http.Client{
		Timeout: 10 * time.Minute,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", server.AdminSocketName)
		}},
	}
	call := func(method, path string) (*http.Response, error) {
		req, _ := http.NewRequest(method, "http://admin"+path, nil)
		resp, err := hc.Do(req)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "connection refused") {
				return nil, &cliError{code: 6, err: "server_not_running",
					msg: fmt.Sprintf("no server is running with data in %s. Start it with 'cubby serve', or pass --data DIR.", dataDir)}
			}
			if strings.Contains(err.Error(), "permission denied") {
				return nil, &cliError{code: 3, err: "permission_denied", msg: "run admin as the same user as the server: " + sock}
			}
			return nil, &cliError{code: 6, err: "network_error", msg: err.Error()}
		}
		if resp.StatusCode >= 300 {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return nil, apiErrFrom(resp, b)
		}
		return resp, nil
	}
	decode := func(resp *http.Response, v any) error {
		defer resp.Body.Close()
		if f.bool("json") {
			io.Copy(os.Stdout, resp.Body)
			return errJSONPrinted
		}
		return json.NewDecoder(resp.Body).Decode(v)
	}

	cmd, rest := f.args[0], f.args[1:]
	needSpace := func() (string, error) {
		if len(rest) != 1 {
			return "", &cliError{code: 64, msg: "admin " + cmd + " takes one space name"}
		}
		return rest[0], nil
	}

	err = func() error {
		switch cmd {
		case "spaces":
			resp, err := call("GET", "/spaces")
			if err != nil {
				return err
			}
			var rows []store.SpaceRow
			if err := decode(resp, &rows); err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "SPACE\tANYONE\tINVITE\tSIZE\tKEYS\tLAST ACTIVE")
			for _, r := range rows {
				name := r.Name
				if r.Pinned {
					name += " (pinned)"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", name, r.Settings.Anyone, r.Settings.Inviters, humanBytes(r.Bytes), r.Keys, time.Unix(r.LastActive, 0).Format("2006-01-02 15:04"))
			}
			return tw.Flush()
		case "stats":
			resp, err := call("GET", "/stats")
			if err != nil {
				return err
			}
			var st server.AdminStats
			if err := decode(resp, &st); err != nil {
				return err
			}
			fmt.Printf("server     %s, up %s\ndata       %s\nspaces     %d of %d\nkeys       %d\nstored     %s of %s\nvisitors   %d (%d have stored something)\nwatches    %d open\n",
				st.Version, st.StartedAgo, st.DataDir, st.Spaces, st.MaxSpaces, st.Keys, humanBytes(st.Bytes), humanBytes(st.MaxBytes), st.Visitors, st.Storing, st.Watches)
			if len(st.Largest) > 0 {
				fmt.Println("largest:")
				for _, r := range st.Largest {
					fmt.Printf("  %-40s %9s %6d keys\n", r.Name, humanBytes(r.Bytes), r.Keys)
				}
			}
			return nil
		case "export":
			name, err := needSpace()
			if err != nil {
				return err
			}
			resp, err := call("GET", "/spaces/"+name+"/export")
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			_, err = io.Copy(os.Stdout, resp.Body)
			return err
		case "delete":
			name, err := needSpace()
			if err != nil {
				return err
			}
			resp, err := call("DELETE", "/spaces/"+name)
			if err != nil {
				return err
			}
			resp.Body.Close()
			fmt.Println("deleted", name)
			return nil
		case "owner":
			if len(rest) != 2 {
				return &cliError{code: 64, msg: "admin owner takes a space and a visitor ID"}
			}
			resp, err := call("PUT", "/spaces/"+url.PathEscape(rest[0])+"/owners/"+url.PathEscape(rest[1]))
			if err != nil {
				return err
			}
			resp.Body.Close()
			fmt.Println(rest[1], "is an owner of", rest[0])
			return nil
		case "enroll":
			if len(rest) != 0 {
				return &cliError{code: 64, msg: "admin enroll takes only --ttl and --label"}
			}
			q := url.Values{}
			if v := f.str("ttl"); v != "" {
				q.Set("ttl", v)
			}
			if v := f.str("label"); v != "" {
				q.Set("label", v)
			}
			resp, err := call("POST", "/enroll?"+q.Encode())
			if err != nil {
				return err
			}
			var out struct {
				ID, Code, Label, Server string
				Expires                 int64
			}
			if err := decode(resp, &out); err != nil {
				return err
			}
			fmt.Println(out.Code)
			fmt.Fprintf(os.Stderr, "%s, one use, until %s. It makes one person a creator: cubby join %s (CLI),\nor any page that loads kv.js from this server, opened with #enroll=%s at the end of its address.\n",
				out.ID, time.UnixMilli(out.Expires).Format("2006-01-02 15:04"), out.Code, out.Code)
			return nil
		case "visitors":
			if len(rest) != 0 {
				return &cliError{code: 64, msg: "admin visitors takes only --creators"}
			}
			resp, err := call("GET", "/visitors")
			if err != nil {
				return err
			}
			var rows []store.VisitorRow
			if err := decode(resp, &rows); err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "VISITOR\tCREATOR\tOWNS\tDEVICES\tLAST SEEN\tNOTE")
			for _, r := range rows {
				if f.bool("creators") && !r.Creator {
					continue
				}
				creator := "-"
				if r.Creator {
					creator = time.UnixMilli(r.CreatorSince).Format("2006-01-02")
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%s\n", r.ID, creator, r.Owns, r.Devices, time.Unix(r.LastSeen, 0).Format("2006-01-02 15:04"), r.CreatorNote)
			}
			return tw.Flush()
		case "creator":
			if len(rest) != 2 || (rest[0] != "add" && rest[0] != "rm") {
				return &cliError{code: 64, msg: "admin creator takes add or rm, and a visitor ID"}
			}
			method, path := "PUT", "/visitors/"+url.PathEscape(rest[1])+"/creator"
			if rest[0] == "rm" {
				method = "DELETE"
			} else if l := f.str("label"); l != "" {
				path += "?note=" + url.QueryEscape(l)
			}
			resp, err := call(method, path)
			if err != nil {
				return err
			}
			resp.Body.Close()
			if rest[0] == "add" {
				fmt.Println(rest[1], "may create spaces")
			} else {
				fmt.Println(rest[1], "may no longer create spaces; their spaces stay")
			}
			return nil
		case "purge":
			if len(rest) != 1 {
				return &cliError{code: 64, msg: "admin purge takes a visitor ID"}
			}
			resp, err := call("DELETE", "/visitors/"+url.PathEscape(rest[0]))
			if err != nil {
				return err
			}
			resp.Body.Close()
			fmt.Println("deleted", rest[0])
			return nil
		case "cleanup":
			resp, err := call("POST", "/cleanup")
			if err != nil {
				return err
			}
			var rep store.CleanupReport
			if err := decode(resp, &rep); err != nil {
				return err
			}
			fmt.Printf("removed %d visitors, %d tombstones, %d spaces\n", rep.Visitors, rep.Tombstones, rep.Spaces)
			return nil
		}
		return &cliError{code: 64, msg: fmt.Sprintf("unknown admin command %q", cmd)}
	}()

	var ce *cliError
	switch {
	case err == nil, errors.Is(err, errJSONPrinted):
		return 0
	case errors.As(err, &ce):
		if ce.code == 64 {
			fmt.Fprintf(os.Stderr, "cubby: %s\n\n%s", ce.msg, adminUsage)
			return 64
		}
		fmt.Fprintf(os.Stderr, "cubby: %s: %s\n", ce.err, ce.msg)
		return ce.code
	}
	fmt.Fprintln(os.Stderr, "cubby:", err)
	return 6
}

var errJSONPrinted = errors.New("printed as JSON")

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
