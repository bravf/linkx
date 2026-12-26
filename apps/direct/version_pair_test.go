//go:build linkx_et_test && cgo && (darwin || windows)

package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"linkx.local/cloud/directory"
	"linkx.local/cloud/fabric"
	"linkx.local/direct/internal/easytier"
)

// Compile this file against the two revisions under test. The local pipes
// synchronize pairing only. All service transfers use actual v5 connections.
func TestVersionPair(t *testing.T) {
	old := os.Getenv("LINKX_VERSION_TEST_BINARY")
	child := os.Getenv("LINKX_VERSION_CHILD") == "1"
	if !child && old == "" {
		t.Skip("run scripts/transport-interop.sh")
	}
	lib := easytier.Loopback(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA"))
	if lib == nil {
		t.Fatal("native test library")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	scan := bufio.NewScanner(os.Stdin)
	var output io.Writer = os.Stdout
	var cmd *exec.Cmd
	var address string
	read := func() string {
		t.Helper()
		if !scan.Scan() {
			t.Fatal("missing partner message", scan.Err())
		}
		return scan.Text()
	}
	if child {
		address = read()
		u, e := url.Parse(address)
		if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
			t.Fatal("expected loopback fixture")
		}
	} else {
		db, e := directory.New("")
		check(e)
		mux := http.NewServeMux()
		mux.Handle("/devices", db)
		mux.Handle("/control", fabric.NewHub(db))
		mux.Handle("/seed", fabric.NewGateway(db, easytier.FixtureSeed))
		srv := httptest.NewServer(mux)
		defer srv.Close()
		address = srv.URL
		cmd = exec.CommandContext(ctx, old, "-test.run=^TestVersionPair$", "-test.timeout=90s")
		cmd.Env = append(os.Environ(), "LINKX_VERSION_CHILD=1")
		cmd.Stderr = os.Stderr
		in, e := cmd.StdinPipe()
		check(e)
		defer in.Close()
		output = in
		out, e := cmd.StdoutPipe()
		check(e)
		scan = bufio.NewScanner(out)
		check(cmd.Start())
		defer func() {
			cancel()
			if cmd.ProcessState == nil {
				cmd.Wait()
			}
		}()
		fmt.Fprintln(output, address)
	}
	m, e := loadManagerWithEngine(filepath.Join(t.TempDir(), "device"), true, &easytier.RoutedFixture{LoopbackFactory: lib})
	check(e)
	defer m.dispatch(input{Action: "shutdown"})
	m.mu.Lock()
	m.api = address
	m.mail.url = address + "/devices"
	m.mu.Unlock()
	do := func(i input) overview {
		t.Helper()
		v := m.dispatch(i)
		if v.Error != "" {
			t.Fatal(i.Action, v.Error)
		}
		return v
	}
	syncNow := func() overview { return do(input{Action: "syncdevices"}) }
	local := syncNow()
	if child {
		fmt.Fprintln(output, local.Self.Number)
		if read() != "request" {
			t.Fatal("request")
		}
		inbox := syncNow()
		if len(inbox.Requests) != 1 {
			t.Fatal("inbox")
		}
		do(input{Action: "approve", ID: inbox.Requests[0].ID})
		fmt.Fprintln(output, "approved")
	} else {
		do(input{Action: "request", ID: read(), Message: "test"})
		fmt.Fprintln(output, "request")
		if got := read(); got != "approved" {
			t.Fatal(got)
		}
		syncNow()
	}
	key, _ := randomID()
	m.mu.Lock()
	if len(m.cfg.Peers) != 1 {
		m.mu.Unlock()
		t.Fatal("missing pairing")
	}
	peer := m.cfg.Peers[0].ID
	m.cfg.Rules = []rule{{service: service{ID: key, Name: "fixture", IP: "172.29.251.109", Port: 8080}, Peers: []string{peer}, Enabled: true}}
	m.syncAll()
	m.mu.Unlock()
	for {
		m.mu.Lock()
		l := m.links[peer]
		ready := l != nil && l.admitting(time.Now()) && len(l.remote) == 1
		m.mu.Unlock()
		if ready {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, bulk := range []bool{false, true} {
		_, _, err := loadRequest(m, bulk)
		check(err)
	}
	fmt.Fprintln(output, "done")
	if got := read(); got != "done" {
		t.Fatal(got)
	}
	m.mu.Lock()
	l := m.links[peer]
	version := l.peerVersion
	want := "tcp"
	if os.Getenv("LINKX_VERSION_QUIC") == "1" {
		want = "quic"
	}
	transport := func(n *demandNetwork) string {
		if n == nil || n.mux == nil {
			return "missing"
		}
		switch any(n.mux).(type) {
		case *yamux.Session:
			return "tcp"
		case interface{ RTT() time.Duration }:
			return "quic"
		default:
			return "unknown"
		}
	}
	in, out := transport(l.inbound), transport(l.outbound)
	m.mu.Unlock()
	if in != want || out != want || version == clientVersion {
		t.Fatal("unexpected mixed-version transport", version, in, out, want)
	}
	if child {
		fmt.Fprintln(output, "checked")
		if read() != "checked" {
			t.Fatal("verification")
		}
	} else {
		if got := read(); got != "checked" {
			t.Fatal(got)
		}
		fmt.Fprintln(output, "checked")
		for scan.Scan() {
			t.Log(scan.Text())
		}
		check(cmd.Wait())
		t.Logf("%s and %s: approved, bidirectional %s, bodies verified", clientVersion, version, want)
	}
}
