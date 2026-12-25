package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInstallerSyntax(t *testing.T) {
	for _, s := range []string{removeScript, installScript} {
		c := exec.Command("/bin/sh", "-n")
		c.Stdin = strings.NewReader(s)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("sh: %s", out)
		}
	}
	if out, err := exec.Command("/usr/bin/osacompile", "-o", filepath.Join(t.TempDir(), "installer.scpt"), "-e", authorize).CombinedOutput(); err != nil {
		t.Fatalf("AppleScript: %s", out)
	}
	if identity() == "" {
		t.Fatal("expected test process identity")
	}
	c := exec.Command("/usr/bin/plutil", "-lint", "-")
	c.Stdin = strings.NewReader(launchPlist(os.Getuid(), identity()))
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("plist: %s", out)
	}
}

// Exercise the real quoting, digest check and file staging in isolated
// directories. Never use authorization or load a job in a unit test.
func TestStagingAndRemoval(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"PrivilegedHelperTools", "LaunchDaemons"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	exe, _ := os.Executable()
	file, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(file))
	path := filepath.Join(dir, "LinkX's helper")
	if err = os.WriteFile(path, file, 0755); err != nil {
		t.Fatal(err)
	}
	plist := launchPlist(os.Getuid(), identity())
	script := strings.Replace(authorize, " with administrator privileges with prompt (item 1 of argv)", "", 1)
	// Model asynchronous removal and an additional EALREADY on bootstrap.
	ctl := filepath.Join(dir, "launchctl")
	if err = os.WriteFile(ctl, []byte(`#!/bin/sh
cd "$(dirname "$0")" || exit 1
echo "$1" >> calls
case "$1" in
 print)
    if test -e denied; then exit 1; fi
    if test -e stopping && ! test -e stuck; then
      if test -e polled; then
        rm -f loaded stopping polled
      else
        touch polled
      fi
    fi
    test -e loaded || exit 113 ;;
 bootout) touch stopping ;;
 bootstrap)
    if test -e stopping; then touch race; exit 37; fi
    if test -e fail; then exit 37; fi
    if test -e retry; then rm retry; exit 37; fi
    touch loaded ;;
 *) exit 2 ;;
esac
`), 0755); err != nil {
		t.Fatal(err)
	}
	mark := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	mark("loaded")
	mark("retry")
	transform := strings.NewReplacer("/Library/", dir+"/", "/var/run/", dir+"/", "/bin/launchctl", `"`+ctl+`"`, "/bin/sleep", "/usr/bin/true", "remaining=175", "remaining=3", `-f %u "$parent")" = 0`, fmt.Sprintf(`-f %%u "$parent")" = %d`, os.Getuid()))
	run := func(body, sha string) error {
		cmd := exec.Command("/usr/bin/osascript", "-e", script, "--", "test", transform.Replace(body), "linkx", path, sha, plist)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w %s", err, out)
		}
		return nil
	}
	if err = run(installScript, strings.Repeat("f", 64)); err == nil {
		t.Fatal("accepted untrusted copy")
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("unverified package touched launchd")
	}
	if err = run(installScript, digest); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || strings.Count(string(calls), "bootstrap") != 2 || strings.Count(string(calls), "bootout") != 1 {
		t.Fatalf("unexpected launchctl sequence: %s (%v)", calls, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "race")); !os.IsNotExist(err) {
		t.Fatal("attempted bootstrap before the previous job disappeared")
	}
	content, err := os.ReadFile(transform.Replace(servicePlist))
	if err != nil || strings.TrimSpace(string(content)) != plist {
		t.Fatal("unexpected staged plist", err)
	}
	for _, mode := range []string{"denied", "stuck"} {
		mark(mode)
		if err = run(removeScript, digest); err == nil {
			t.Fatalf("ignored %s service", mode)
		}
		for _, name := range []string{serviceExe, servicePlist} {
			if _, err := os.Stat(transform.Replace(name)); err != nil {
				t.Fatal("removed live job files", err)
			}
		}
		if err := os.Remove(filepath.Join(dir, mode)); err != nil {
			t.Fatal(err)
		}
	}
	if err = run(removeScript, digest); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{serviceExe, servicePlist} {
		if _, err := os.Stat(transform.Replace(name)); !os.IsNotExist(err) {
			t.Fatal("staged file survived removal")
		}
	}
	mark("fail")
	mark("calls")
	if err = run(installScript, digest); err == nil || !strings.Contains(err.Error(), "LINKX_START_FAILED") {
		t.Fatalf("permanent bootstrap failure: %v", err)
	}
	calls, err = os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || strings.Count(string(calls), "bootstrap") != 5 {
		t.Fatalf("expected bounded retries: %s (%v)", calls, err)
	}
}

func TestHelperRecovery(t *testing.T) {
	denied := componentIssue("cancelled")
	for _, tt := range []struct {
		name, status           string
		first, repairErr, want error
		dials, repairs         int
	}{
		{"normal", "ready", nil, nil, nil, 1, 0},
		{"launchd recovered", "stopped", nil, nil, nil, 1, 0},
		{"missing job", "stopped", syscall.ENOENT, nil, nil, 2, 1},
		{"stale socket", "ready", syscall.ECONNREFUSED, nil, nil, 2, 1},
		{"untrusted", "ready", syscall.EACCES, nil, syscall.EACCES, 1, 0},
		{"cancelled", "stopped", syscall.ENOENT, denied, denied, 1, 1},
		{"new version", "update", nil, nil, nil, 1, 1},
		{"first install", "missing", nil, nil, nil, 1, 1},
		{"still down", "update", syscall.ENOENT, nil, syscall.ENOENT, 1, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dials, repairs := 0, 0
			c, peer := net.Pipe()
			defer c.Close()
			defer peer.Close()
			got, err := connectHelper(tt.status, func(time.Duration) (net.Conn, error) {
				dials++
				if dials == 1 && tt.first != nil {
					return nil, &net.OpError{Op: "dial", Err: tt.first}
				}
				return c, nil
			}, func() error { repairs++; return tt.repairErr })
			if !errors.Is(err, tt.want) || (err == nil && got != c) || dials != tt.dials || repairs != tt.repairs {
				t.Fatalf("err=%v, dials=%d, repairs=%d", err, dials, repairs)
			}
		})
	}
}

func TestHelperRejectsUserSocket(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("requires non-root peer")
	}
	path := filepath.Join(t.TempDir(), "test.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if c, err := waitForHelper(path, time.Second); err == nil || c != nil {
		t.Fatal("accepted a service without root credentials")
	}
}

func TestComponentFailureWaitsForExplicitRetry(t *testing.T) {
	m := &manager{cfg: config{Peers: []trust{{device: device{ID: "B"}}}}, links: map[string]*link{}}
	l := m.newLink(false, "", "B")
	defer l.cancel()
	m.links["B"] = l
	l.online = true
	l.remote = []service{{ID: "1", IP: "10.42.0.20", Port: 80}}
	const issue = componentIssue("已取消网络组件授权")
	m.launch = func(string, []string) error { return fmt.Errorf("private detail: %w", issue) }
	m.mu.Lock()
	m.ensureAccess()
	m.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		m.mu.Lock()
		if m.network == nil {
			defer m.mu.Unlock()
			if m.netNote != issue.Error() {
				t.Fatalf("unexpected error text: %s", m.netNote)
			}
			m.ensureAccess()
			if m.network != nil {
				t.Fatal("retried after cancellation")
			}
			return
		}
		m.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("network launch still pending")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
