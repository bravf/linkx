//go:build linkx_et_test

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"

	"linkx.local/cloud/fabric"
)

// Keep the native process supervisor out of the FFI client. In particular,
// Rust signal handlers and the Go test runner must not compete for SIGCHLD.
// A private pipe owns the lifetime of the whole fixture, including on EOF.
func TestSeedSupervisor(t *testing.T) {
	if os.Getenv("LINKX_SEED_CHILD") != "1" {
		t.Skip("helper")
	}
	factory := fabric.NativeCore(os.Getenv("LINKX_TEST_CORE"))
	stop := map[string]func(){}
	defer func() {
		for _, f := range stop {
			f()
		}
	}()
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		s := scan.Text()
		if len(s) != 33 {
			t.Fatal("invalid request")
		}
		name := s[1:]
		if s[0] == '-' {
			if f := stop[name]; f != nil {
				f()
				delete(stop, name)
			}
			fmt.Println("stopped")
			continue
		}
		if stop[name] != nil {
			fmt.Println("failed")
			continue
		}
		addr, release, err := factory(t.Context(), name)
		if err != nil {
			fmt.Println("failed")
			continue
		}
		stop[name] = release
		fmt.Println(addr)
	}
}
func supervisedCore(t *testing.T) fabric.Factory {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestSeedSupervisor$", "-test.timeout=0")
	cmd.Env = append(os.Environ(), "LINKX_SEED_CHILD=1")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scan := bufio.NewScanner(out)
	var mu sync.Mutex
	closed := false
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	request := func(line string) string {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return ""
		}
		if _, err := fmt.Fprintln(in, line); err != nil || !scan.Scan() {
			return ""
		}
		return scan.Text()
	}
	return func(ctx context.Context, name string) (string, func(), error) {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		addr := request("+" + name)
		if addr == "" || addr == "failed" {
			return "", nil, errors.New("seed startup failed")
		}
		return addr, sync.OnceFunc(func() { request("-" + name) }), nil
	}
}
