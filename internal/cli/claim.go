package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/timjaanson/cubby/internal/config"
)

// claim is first-one-wins over one key: written with ifVersion 0 and a
// ttl, kept alive while the command runs, marked done when it succeeds and
// deleted when it fails. It is not a fence: a client that lost its claim
// may still be finishing.
func (c *client) claim(f *flags) error {
	if len(f.args) < 1 {
		return usageCli("claim takes a path, then optionally -- and a command")
	}
	p, err := c.parsePath(f.args[0])
	if err != nil {
		return err
	}
	if p.isPattern() || p.area == "by/*" {
		return usageCli("claim takes one key, not a pattern")
	}
	ttlText := "1m"
	if f.has("ttl") {
		ttlText = f.str("ttl")
	}
	ttl, err := config.ParseDuration(ttlText)
	if err != nil || ttl < 15*time.Second {
		return usageCli("--ttl is a duration of at least 15s, like 30s, 5m or 1h")
	}
	q := url.Values{"ttl": {ttlText}}
	working := []byte(`{"state":"working"}`)
	zero := int64(0)
	ver, _, err := c.put(p, working, &zero, q)
	var ce *cliError
	if errors.As(err, &ce) && ce.err == "version_conflict" {
		return c.claimTaken(p)
	}
	if err != nil {
		return err
	}
	cmdArgs := f.args[1:]
	if len(cmdArgs) == 0 {
		fmt.Println(ver)
		return nil
	}

	cmd := exec.Command(cmdArgs[0], cmdArgs[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "KV_CLAIM="+p.String())
	if err := cmd.Start(); err != nil {
		c.put(p, nil, &ver)
		return &cliError{code: 5, err: "command_failed", msg: err.Error()}
	}
	// Ctrl-C and kill reach the command; the claim is settled after it ends.
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	go func() {
		for s := range sigs {
			cmd.Process.Signal(s)
		}
	}()

	stop, lost := make(chan struct{}), make(chan struct{})
	renewed := make(chan int64, 1)
	go func() {
		cur, last := ver, time.Now()
		defer func() { renewed <- cur }()
		tick := time.NewTicker(ttl / 3)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			v, _, err := c.put(p, working, &cur, q)
			if err == nil {
				cur, last = v, time.Now()
				continue
			}
			var ce *cliError
			gone := errors.As(err, &ce) && (ce.err == "version_conflict" || ce.err == "not_found")
			if gone || time.Since(last) > ttl {
				fmt.Fprintf(os.Stderr, "cubby: lost the claim on %s (%v); stopping the command\n", p, err)
				close(lost)
				cmd.Process.Signal(syscall.SIGTERM)
				return
			}
		}
	}()
	runErr := cmd.Wait()
	close(stop)
	cur := <-renewed
	select {
	case <-lost:
		return &cliError{code: 2, err: "claim_lost", msg: "another client may take over " + p.String() + "; the command was stopped"}
	default:
	}
	if runErr == nil {
		if _, _, err := c.put(p, []byte(`{"state":"done"}`), &cur); err != nil {
			return fmt.Errorf("the command succeeded, but marking %s done failed: %w", p, err)
		}
		return nil
	}
	c.put(p, nil, &cur) // released, so another client may try
	code := 1
	var ee *exec.ExitError
	if errors.As(runErr, &ee) && ee.ExitCode() > 0 {
		code = ee.ExitCode()
	}
	return &cliError{code: code, err: "command_failed", msg: fmt.Sprintf("%v; released %s for another try", runErr, p)}
}

// claimTaken explains why a claim was refused: someone is working on it,
// or it's done.
func (c *client) claimTaken(p kvPath) error {
	resp, b, err := c.fetchResponse(p)
	var st struct{ State string }
	if err == nil {
		json.Unmarshal(b, &st)
	}
	by := "another client"
	if resp != nil && resp.Header.Get("KV-By") != "" {
		by = resp.Header.Get("KV-By")
	}
	if st.State == "done" {
		return &cliError{code: 2, err: "claim_done", msg: p.String() + " is already done (by " + by + ")"}
	}
	return &cliError{code: 2, err: "claim_taken", msg: by + " holds " + p.String()}
}
