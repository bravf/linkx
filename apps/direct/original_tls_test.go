package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"linkx.local/direct/internal/adapter"
	"linkx.local/direct/internal/testnic"
)

// Use a test NIC for the user's TCP stack and an in-memory paired session.
// The HTTPS origin itself listens on a real loopback socket. The client must
// verify its certificate for the original hostname, not the numeric alias.
func TestOriginalNamePreservesTLS(t *testing.T) {
	t.Run("tcp", func(t *testing.T) { verifyTLSOrigin(t, false) })
	t.Run("quic", func(t *testing.T) { verifyTLSOrigin(t, true) })
}
func verifyTLSOrigin(t *testing.T, quic bool) {
	const name = "example.com"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.TLS.ServerName+" "+r.Host)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	a := &manager{path: filepath.Join(t.TempDir(), "a"), cfg: config{Peers: []trust{{device: device{ID: "b"}}}}}
	b := &manager{path: filepath.Join(t.TempDir(), "b"), cfg: config{Peers: []trust{{device: device{ID: "a"}}}}}
	ab, ba := a.newLink(false, "", "b"), b.newLink(true, "", "a")
	defer ab.cancel()
	defer ba.cancel()
	a.links = map[string]*link{"b": ab}
	b.links = map[string]*link{"a": ba}
	ab.online, ba.online = true, true

	var e error
	out, in := ab.newDemand(false, "test"), ba.newDemand(true, "test")
	if quic {
		out.mux, in.mux = negotiatedPair(t, "quic")
	} else {
		x, y := net.Pipe()
		out.mux, e = yamux.Client(x, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer out.mux.Close()
		in.mux, e = yamux.Server(y, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer in.mux.Close()
	}
	close(out.ready)
	close(in.ready)
	go in.accept()
	v := b.dispatch(input{Action: "save", Name: "web", Kind: "endpoint", IP: "127.0.0.1", Domain: name, Port: port, Peers: []string{"a"}})
	if v.Error != "" {
		t.Fatal(v.Error)
	}
	select {
	case msg := <-ba.queue:
		if e = ab.receive(msg, false); e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("no grant")
	}
	hosts := make(chan *testnic.Net, 1)
	a.mu.Lock()
	a.launch = func(_ string, args []string) error {
		return adapter.Run(args, func(ip netip.Addr) (adapter.Adapter, error) {
			dev, h, e := testnic.New(ip)
			hosts <- h
			return testNIC{dev}, e
		})
	}
	a.ensureAccess()
	a.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	defer func() { a.mu.Lock(); defer a.mu.Unlock(); a.stopNetwork("") }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var host *testnic.Net
	select {
	case host = <-hosts:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	wait := func(isReady func(overview) bool) overview {
		for {
			current := a.dispatch(input{Action: "state"})
			if isReady(current) {
				return current
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(30 * time.Millisecond):
			}
		}
	}
	wait(func(o overview) bool { return o.Access.Phase == "ready" })
	q := input{Action: "original", Peer: "b", ID: v.Rules[0].ID, Name: "web", Domain: name, IP: "127.0.0.1", Port: port, Enabled: true}
	// No per-service command should be necessary.
	live := wait(func(o overview) bool { return o.Peers[0].Services[0].Original == "ready" })
	ip := netip.MustParseAddr(live.Peers[0].Services[0].OriginalIP)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return host.DialContextTCPAddrPort(ctx, netip.AddrPortFrom(ip, uint16(port)))
	}}
	client := http.Client{Transport: transport, Timeout: 5 * time.Second}
	authority := net.JoinHostPort(name, strconv.Itoa(port))
	resp, e := client.Get("https://" + authority + "/")
	if e != nil {
		t.Fatal(e)
	}
	body, e := io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil || string(body) != name+" "+authority || len(resp.TLS.VerifiedChains) == 0 {
		t.Fatalf("TLS origin changed: %s %v", body, e)
	}
	q.Enabled = false
	a.dispatch(q)
	wait(func(o overview) bool { return o.Access.Count == 0 })
	if res, err := client.Get("https://" + authority + "/"); err == nil {
		res.Body.Close()
		t.Fatal("closed mapping still works")
	}
}
