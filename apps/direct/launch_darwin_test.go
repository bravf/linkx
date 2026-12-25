package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	transform := strings.NewReplacer("/Library/", dir+"/", "/var/run/", dir+"/", "/bin/launchctl", "/usr/bin/true", `-f %u "$parent")" = 0`, fmt.Sprintf(`-f %%u "$parent")" = %d`, os.Getuid()))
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
	if err = run(installScript, digest); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(transform.Replace(servicePlist))
	if err != nil || strings.TrimSpace(string(content)) != plist {
		t.Fatal("unexpected staged plist", err)
	}
	if err = run(removeScript, digest); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{serviceExe, servicePlist} {
		if _, err := os.Stat(transform.Replace(name)); !os.IsNotExist(err) {
			t.Fatal("staged file survived removal")
		}
	}
}
