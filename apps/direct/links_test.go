package main

import (
	"bytes"
	"context"
	"encoding/json"
	"golang.zx2c4.com/wireguard/tun"
	"io"
	"linkx.local/cloud/directory"
	"linkx.local/direct/internal/adapter"
	"linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/netipc"
	"linkx.local/direct/internal/netservice"
	"linkx.local/direct/internal/testnic"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testDiscovery(t *testing.T) {
	if os.Getenv("LINKX_TEST_DISCOVERY") == "1" {
		return
	}
	var mu sync.Mutex
	codes := map[string]discoveryResponse{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		switch r.Method {
		case "DELETE":
			delete(codes, path+"/offer")
			delete(codes, path+"/answer")
		case "GET":
			if v, ok := codes[path]; ok {
				json.NewEncoder(w).Encode(v)
			} else {
				w.WriteHeader(404)
			}
		default:
			if r.Method == "POST" {
				path += "/offer"
			}
			if _, ok := codes[path]; ok {
				w.WriteHeader(409)
				return
			}
			var v discoveryResponse
			json.NewDecoder(r.Body).Decode(&v)
			codes[path] = v
		}
	}))
	old := discoveryAPI
	discoveryAPI = srv.URL
	t.Cleanup(func() { srv.Close(); discoveryAPI = old })
}

type testNIC struct{ tun.Device }

func (testNIC) SyncNames(req map[string]netip.Addr) (map[string]bool, error) {
	ok := make(map[string]bool)
	for name := range req {
		ok[name] = true
	}
	return ok, nil
}
func (testNIC) SyncZones(v []string) []string { return v }
func (testNIC) Add(netip.Prefix) error        { return nil }
func (testNIC) Remove(netip.Prefix) error     { return nil }
func TestThreeDevices(t *testing.T) {
	testDiscovery(t)
	exerciseThree(t, false)
}

func TestRelayFallback(t *testing.T) {
	if addr := os.Getenv("LINKX_TEST_LOCAL"); strings.HasPrefix(addr, "http://127.0.0.1:") {
		old := discoveryAPI
		discoveryAPI = addr + "/api/v1"
		t.Cleanup(func() { discoveryAPI = old })
	} else if os.Getenv("LINKX_TEST_DISCOVERY") != "1" {
		t.Skip("requires live or local LinkX signaling")
	}
	exerciseThree(t, true)
}

func exerciseThree(t *testing.T, relay bool) {
	exerciseTransport(t, relay, nil)
}
func exerciseTransport(t *testing.T, relay bool, upgrade *delayedFactory) {
	store, err := directory.New("")
	if err != nil {
		t.Fatal(err)
	}
	mail := httptest.NewServer(store)
	t.Cleanup(mail.Close)
	dir := t.TempDir()
	working := map[*manager]*testnic.Net{}
	newClient := func(name string) *manager {
		var engine easytier.Factory
		if upgrade != nil {
			engine = upgrade
		}
		m, e := loadManagerWithICE(filepath.Join(dir, name), true, relay, engine)
		if e != nil {
			t.Fatal(e)
		}
		m.mail.url = mail.URL
		t.Cleanup(func() { m.dispatch(input{Action: "shutdown"}) })
		clients := make(chan *testnic.Net, 1)
		ln, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithCancel(context.Background())
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			netservice.Serve(ctx, ln, func(net.Conn) bool { return true }, func(ctx context.Context, args []string) error {
				return adapter.RunContext(ctx, args, func(ip netip.Addr) (adapter.Adapter, error) {
					dev, host, e := testnic.New(ip)
					clients <- host
					return testNIC{dev}, e
				})
			})
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				t.Error("network service did not shut down")
			}
		})
		m.mu.Lock()
		err := m.startNetwork(func(_ string, args []string) error {
			c, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
			if err != nil {
				return err
			}
			return netservice.Request(c, args)
		})
		m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case working[m] = <-clients:
		case <-time.After(10 * time.Second):
			t.Fatal("helper handshake timeout")
		}
		return m
	}
	do := func(m *manager, q input) overview {
		t.Helper()
		v := m.dispatch(q)
		if v.Error != "" {
			t.Fatalf("%s: %s", q.Action, v.Error)
		}
		return v
	}
	state := func(m *manager) overview { return do(m, input{Action: "state"}) }
	wait := func(m *manager, f func(overview) bool) overview {
		t.Helper()
		for end := time.Now().Add(35 * time.Second); time.Now().Before(end); {
			v := state(m)
			if v.Access.Note != "" {
				t.Fatal(v.Access.Note)
			}
			if f(v) {
				return v
			}
			time.Sleep(40 * time.Millisecond)
		}
		v := state(m)
		t.Fatalf("timeout, peers=%d pending=%t access=%+v", len(v.Peers), len(v.Requests) > 0, v.Access)
		return v
	}
	pair := func(a, b *manager) {
		target := do(b, input{Action: "syncdevices"})
		do(a, input{Action: "request", ID: target.Self.Number, Message: "家庭电脑"})
		inbox := do(b, input{Action: "syncdevices"})
		if len(inbox.Requests) != 1 || inbox.Requests[0].Message != "家庭电脑" || inbox.Requests[0].Invalid {
			t.Fatal("invalid inbox")
		}
		do(b, input{Action: "approve", ID: inbox.Requests[0].ID})
		do(a, input{Action: "syncdevices"})
		for _, m := range []*manager{a, b} {
			wait(m, func(v overview) bool {
				return len(v.Peers) > 0 && v.Peers[len(v.Peers)-1].Status == "online" && v.Peers[len(v.Peers)-1].Relayed == relay
			})
		}
		if relay && (os.Getenv("LINKX_TEST_LOCAL") != "" || os.Getenv("LINKX_TEST_REPAIR") == "1") {
			for _, m := range []*manager{a, b} {
				view := wait(m, func(v overview) bool { r := v.Peers[len(v.Peers)-1].LocalReport; return r != nil && r.RelayLanes == 2 })
				t.Logf("two independent relay lanes, online after %dms", view.Peers[len(view.Peers)-1].LocalReport.OnlineMS)
			}
			a.mu.Lock()
			pool := a.links[target.Self.ID].relayPool.Load()
			a.mu.Unlock()
			if pool == nil || !pool.repair {
				t.Fatal("renewal unavailable")
			}
			pool.mu.Lock()
			lost := pool.paths[1]
			kept := pool.paths[0]
			pool.mu.Unlock()
			lost.mux.Close()
			wait(a, func(overview) bool {
				pool.mu.Lock()
				defer pool.mu.Unlock()
				return pool.paths[1] != nil && pool.paths[1] != lost && pool.paths[0] == kept
			})
			t.Log("relay lane restored with a fresh ticket; sibling unchanged")
		}
		t.Logf("pair verified, relay=%v", relay)
	}
	a, b, c := newClient("a"), newClient("b"), newClient("c")
	pair(a, b)
	pair(c, a)
	va, vb, vc := state(a), state(b), state(c)
	if len(va.Peers) != 2 || va.Peers[0].ID != vb.Self.ID || va.Peers[1].ID != vc.Self.ID {
		t.Fatal("incorrect peer list")
	}
	share := func(m *manager, id, name string) string {
		key, _ := randomID()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.cfg.Rules = append(m.cfg.Rules, rule{service: service{ID: key, Name: name, IP: "172.29.251.109", Port: 8080}, Peers: []string{id}, Enabled: true})
		if e := m.save(); e != nil {
			t.Fatal(e)
		}
		m.syncAll()
		return key
	}
	first := share(a, vb.Self.ID, "one")
	share(a, vc.Self.ID, "two")
	share(b, va.Self.ID, "three")
	share(c, va.Self.ID, "four")
	endpoint := netip.MustParseAddrPort("172.29.251.109:8080")
	read := func(m *manager, name string) {
		t.Helper()
		v := wait(m, func(v overview) bool { return len(v.Peers[0].Services) == 1 && v.Peers[0].Services[0].Route == "ready" })
		if v.Peers[0].Services[0].Name != name {
			t.Fatal("unauthorized service visible")
		}
		client := http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return working[m].DialContextTCPAddrPort(ctx, netip.MustParseAddrPort(address))
		}}}
		res, e := client.Get("http://" + endpoint.String())
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, e := io.ReadAll(res.Body)
		if e != nil || !strings.Contains(string(data), "两台设备已直连") {
			t.Fatalf("reply length=%d read=%v", len(data), e)
		}
	}
	read(b, "one")
	read(c, "two")
	read(a, "three")
	// Keep simultaneous streams open in both directions. The first request
	// line must be acknowledged by the remote grant before we change access.
	hold := func(m *manager, name string) net.Conn {
		t.Helper()
		// Path changes and lane-ready events can arrive after the access
		// acknowledgement and before the next poll. Require a new access
		// record for this specific service, even if it is no longer first.
		accesses := func(v overview) int {
			count := 0
			for _, r := range v.Logs {
				if r.Event == "本机访问 · "+name {
					count++
				}
			}
			return count
		}
		before := state(m)
		prior := accesses(before)
		c, err := working[m].DialTCPAddrPort(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if _, err = c.Write([]byte("GET / HTTP/1.1\r\n")); err != nil {
			t.Fatal(err)
		}
		wait(m, func(v overview) bool {
			if v.Peers[0].Sent <= before.Peers[0].Sent || accesses(v) <= prior {
				return false
			}
			if v.Logs[0].Event != "本机访问 · "+name {
				t.Logf("access verified alongside concurrent event: %s", v.Logs[0].Event)
			}
			return true
		})
		return c
	}
	closed := func(c net.Conn) {
		t.Helper()
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := c.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
			t.Fatalf("revoked stream not closed: %v", err)
		}
	}
	finish := func(c net.Conn) {
		t.Helper()
		c.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err := c.Write([]byte("\r\n")); err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(c)
		if err != nil || !strings.Contains(string(data), "两台设备已直连") {
			t.Fatalf("independent stream was interrupted: len=%d err=%v", len(data), err)
		}
		c.Close()
	}
	wait(a, func(v overview) bool {
		return len(v.Peers[1].Services) == 1 && v.Peers[1].Services[0].Route == "shadowed"
	})
	if upgrade != nil {
		prior := hold(b, "one")
		close(upgrade.ready)
		for _, m := range []*manager{a, b, c} {
			wait(m, func(v overview) bool {
				for _, p := range v.Peers {
					if p.Transport != "easytier" || p.Relayed {
						return false
					}
				}
				return len(v.Peers) > 0
			})
		}
		finish(prior)
		for _, client := range []*manager{a, b, c} {
			wait(client, func(v overview) bool {
				for _, p := range v.Peers {
					if p.RemoteReport == nil || p.RemoteReport.Stage != "direct" || p.LocalReport == nil || p.LocalReport.Stage != "direct" || p.PathFailure != "" {
						return false
					}
				}
				return len(v.Peers) > 0
			})
		}
		// Drive the adaptive pool with real overlapping connections.
		warm := hold(b, "one")
		burst := hold(b, "one")
		// Require all six authenticated data sessions; do not let fallback
		// to the primary or relay hide an unsuccessful upgrade.
		ready := func() *lanePool {
			b.mu.Lock()
			defer b.mu.Unlock()
			d := b.links[va.Self.ID].preferred.Load()
			if d == nil {
				return nil
			}
			return d.pool
		}
		wait(b, func(v overview) bool {
			p := ready()
			return p != nil && p.count() == easytier.DataLanes
		})
		pool := ready()
		finish(warm)
		finish(burst)
		wait(b, func(overview) bool {
			pool.mu.Lock()
			defer pool.mu.Unlock()
			for _, d := range pool.paths {
				if d == nil || d.mux.NumStreams() > 0 {
					return false
				}
			}
			return true
		})
		var modules []net.Conn
		for range easytier.DataLanes {
			modules = append(modules, hold(b, "one"))
		}
		pool.mu.Lock()
		var lanes []*directPath
		for _, lane := range pool.paths {
			if lane != nil && lane.mux.NumStreams() > 0 {
				lanes = append(lanes, lane)
			}
		}
		pool.mu.Unlock()
		if len(lanes) != easytier.DataLanes {
			t.Fatalf("concurrent streams used %d lanes", len(lanes))
		}
		for _, c := range modules {
			finish(c)
		}
		active := hold(b, "one")
		var idle *directPath
		pool.mu.Lock()
		for _, d := range pool.paths {
			if d != nil && d.mux.NumStreams() == 0 {
				idle = d
				break
			}
		}
		pool.mu.Unlock()
		if idle == nil {
			t.Fatal("no idle session")
		}
		idle.mux.Close()
		finish(active)
		wait(b, func(v overview) bool { return ready() == pool && pool.count() == easytier.DataLanes })
		t.Log("six independent authenticated native sessions verified, unrelated stream survived lane repair")
		if os.Getenv("LINKX_IDLE_REPAIR") == "1" {
			time.Sleep(laneIdle)
			wait(b, func(v overview) bool {
				local := v.Peers[0].LocalReport
				return local != nil && local.RelayLanes == 1 && ready() == pool && pool.count() == 2
			})
			first, second := hold(b, "one"), hold(b, "one")
			wait(b, func(overview) bool { return ready() == pool && pool.count() == easytier.DataLanes })
			finish(first)
			finish(second)
			t.Log("idle lanes 6 to 2, relay 2 to 1; demand restored all six")
		}
		t.Log("authenticated path reports exchanged and stale errors cleared")
		t.Log("native direct paths verified while original relay stream survived")
		// Terminate only A–B's EasyTier session. Keep both authenticated
		// control channels and the other pair's current service flow alive.
		independent := hold(c, "two")
		a.mu.Lock()
		direct := a.links[vb.Self.ID].preferred.Load()
		a.mu.Unlock()
		if direct == nil {
			t.Fatal("A-B never switched to direct")
		}
		direct.mux.Close()
		wait(a, func(v overview) bool { return v.Peers[0].Relayed && v.Peers[1].Transport == "easytier" })
		wait(b, func(v overview) bool { return v.Peers[0].Relayed })
		read(b, "one")
		read(a, "three")
		finish(independent)
		wait(a, func(v overview) bool { return v.Peers[0].Transport == "easytier" })
		wait(b, func(v overview) bool { return v.Peers[0].Transport == "easytier" })
		t.Log("native A-B fallback, reverse service, A-C isolation and subsequent direct upgrade verified")
		preserved := hold(b, "one")
		a.mu.Lock()
		relayMux := a.links[vb.Self.ID].mux
		a.mu.Unlock()
		relayMux.Close()
		for _, m := range []*manager{a, b} {
			wait(m, func(v overview) bool {
				return v.Peers[0].Version == clientVersion && v.Peers[0].Control == "直连 · 已接管"
			})
		}
		finish(preserved)
		read(b, "one")
		read(a, "three")
		t.Log("relay outage: active stream survived, bidirectional direct control and services verified")
	}
	fromB, fromC, toB := hold(b, "one"), hold(c, "two"), hold(a, "three")
	do(a, input{Action: "order", Peers: []string{vc.Self.ID, vb.Self.ID}})
	closed(toB)
	read(a, "four")
	toC := hold(a, "four")
	do(a, input{Action: "receive", ID: vc.Self.ID, Enabled: false})
	closed(toC)
	finish(fromC)
	finish(fromB)
	wait(a, func(v overview) bool {
		return v.Peers[0].Services[0].Route == "paused" && v.Peers[1].Services[0].Route == "ready"
	})
	do(a, input{Action: "order", Peers: []string{vb.Self.ID, vc.Self.ID}})
	do(a, input{Action: "receive", ID: vc.Self.ID, Enabled: true})
	read(a, "three")
	conn := hold(b, "one")
	do(a, input{Action: "toggle", ID: first, Enabled: false})
	wait(b, func(v overview) bool { return len(v.Peers[0].Services) == 0 })
	closed(conn)
	wait(b, func(v overview) bool { return v.Access.Count == 0 })
	read(c, "two")
	read(a, "three")
	do(a, input{Action: "toggle", ID: first, Enabled: true})
	read(b, "one")
	do(a, input{Action: "shutdown"})
	a = newClient("a")
	if state(a).Self.ID != va.Self.ID {
		t.Fatal("identity changed on reload")
	}
	wait(a, func(v overview) bool { return v.Peers[0].Status == "online" && v.Peers[1].Status == "online" })
	for _, p := range state(a).Peers {
		if upgrade == nil && p.Relayed != relay {
			t.Fatal("unexpected reconnect transport")
		}
	}
	if upgrade != nil {
		wait(a, func(v overview) bool { return v.Peers[0].Transport == "easytier" && v.Peers[1].Transport == "easytier" })
	}
	for _, p := range state(a).Peers {
		if !p.Assets {
			t.Fatal("static asset capability missing after reconnect")
		}
		if r := p.LocalReport; r != nil {
			t.Logf("reconnect online=%dms direct=%dms relay=%v", r.OnlineMS, r.DirectMS, p.Relayed)
		}
	}
	read(b, "one")
	read(c, "two")
	read(a, "three")
	// Only B receives the UDP grant. Use the real helper, transport and
	// a local echo socket, without installing host routes.
	func() {
		udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		defer udp.Close()
		addr := udp.LocalAddr().(*net.UDPAddr).AddrPort()
		src := binding{Prefix: netip.MustParsePrefix("127.0.0.1/32")}
		a.mu.Lock()
		a.loopbackUDP = target{addr: addr, endpoint: true, source: src.Prefix, stamp: sourceStamp(src)}
		a.mu.Unlock()
		go func() {
			buf := make([]byte, 65535)
			for {
				n, from, e := udp.ReadFromUDP(buf)
				if e != nil {
					return
				}
				if _, err := udp.WriteToUDP(buf[:n], from); err != nil {
					t.Log("echo error", err)
				}
			}
		}()
		v := do(a, input{Action: "batch", Stamp: state(a).Stamp, Items: []input{{Kind: "service", Name: "udp", IP: "172.29.248.42", Port: 7788, Protocol: "udp", Peers: []string{vb.Self.ID}}}})
		id := v.Rules[len(v.Rules)-1].ID
		wait(b, func(x overview) bool {
			ss := x.Peers[0].Services
			return len(ss) == 2 && ss[1].Protocol == "udp" && ss[1].Route == "ready"
		})
		if len(state(c).Peers[0].Services) != 1 {
			t.Fatal("unintended UDP recipient")
		}
		conn, e := working[b].DialUDPAddrPort(netip.MustParseAddrPort("172.29.248.42:7788"))
		if e != nil {
			t.Fatal(e)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(8 * time.Second))
		for _, n := range []int{11, 0, 1, 1300, 4096, 8192} {
			data := bytes.Repeat([]byte{byte(n + 1)}, n)
			if _, e := conn.Write(data); e != nil {
				t.Fatal(e)
			}
			buf := make([]byte, 65535)
			got, e := conn.Read(buf)
			if e != nil || !bytes.Equal(data, buf[:got]) {
				t.Fatalf("UDP %d: received %d, %v", n, got, e)
			}
		}
		b.mu.Lock()
		sent := b.links[va.Self.ID].nativeDatagrams.Load()
		b.mu.Unlock()
		if upgrade != nil && sent < 6 {
			t.Fatalf("native UDP not used, sent=%d", sent)
		}
		t.Logf("native UDP datagrams sent=%d", sent)
		do(a, input{Action: "remove", ID: id})
		wait(b, func(x overview) bool { return len(x.Peers[0].Services) == 1 && x.Access.Count == 1 })
		conn.SetDeadline(time.Now().Add(200 * time.Millisecond))
		conn.Write([]byte("after revoke"))
		if _, e = conn.Read(make([]byte, 512)); e == nil {
			t.Fatal("UDP continued after revocation")
		}
		t.Log("UDP echo, recipient isolation and revocation verified")
	}()
	// A grants one host to B and a subnet only to C. Both use the same
	// encrypted session as their existing service without extra pairing.
	host := do(a, input{Action: "save", Kind: "host", Name: "host", IP: "172.29.248.42", Peers: []string{vb.Self.ID}})
	subnet := do(a, input{Action: "save", Kind: "subnet", Name: "range", IP: "172.29.249.*", Peers: []string{vc.Self.ID}})
	check := func(m *manager, name string, addr string) {
		t.Helper()
		v := wait(m, func(v overview) bool { return len(v.Peers[0].Services) == 2 && v.Peers[0].Services[1].Route == "ready" })
		if v.Peers[0].Services[1].Name != name {
			t.Fatal("wrong grant")
		}
		c, e := working[m].DialTCPAddrPort(netip.MustParseAddrPort(addr))
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, e = c.Write([]byte("GET / HTTP/1.1\r\n\r\n")); e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(c)
		if e != nil || !strings.Contains(string(data), "两台设备已直连") {
			t.Fatalf("range transfer: %v %d", e, len(data))
		}
	}
	check(b, "host", "172.29.248.42:2222")
	check(b, "host", "172.29.248.42:8443")
	check(c, "range", "172.29.249.11:8081")
	check(c, "range", "172.29.249.220:443")
	for _, bad := range []string{"172.29.248.43:2222", "172.29.249.11:8081"} {
		if x, err := working[b].DialTCPAddrPort(netip.MustParseAddrPort(bad)); err == nil {
			x.Close()
			t.Fatal("out of scope", bad)
		}
	}
	do(a, input{Action: "remove", ID: host.Rules[len(host.Rules)-1].ID})
	do(a, input{Action: "remove", ID: subnet.Rules[len(subnet.Rules)-1].ID})
	wait(c, func(v overview) bool { return v.Access.Count == 1 })
	read(c, "two")
	do(a, input{Action: "forget", ID: vb.Self.ID})
	if v := state(a); len(v.Peers) != 1 || v.Rules[0].Enabled || len(v.Rules[0].Peers) != 0 {
		t.Fatal("stale permission")
	}
	read(c, "two")
	read(a, "four")
	// Exercise the desktop automatic receiver on the isolated NIC. No actual
	// system DNS or public route changes. Reserve a synthetic control address.
	c.mu.Lock()
	c.launch = func(string, []string) error { t.Error("unexpected real network launch"); return nil }
	c.network.controlIPs = []netip.Addr{netip.MustParseAddr("192.0.2.2")}
	c.network.controlUntil = time.Now().Add(time.Hour)
	c.mu.Unlock()
	for _, tc := range []struct{ ip, name string }{{"203.0.113.42", ""}, {"2001:db8::42", ""}, {"127.0.0.1", "dev.office.test"}} {
		// The sharing machine is synthetic. Its documentation addresses have
		// no route on the host running this test, especially on IPv4-only CI.
		rule, err := ruleFor(input{Kind: "endpoint", IP: tc.ip, Name: "origin", Port: 8443, Domain: tc.name, Draft: true})
		if err != nil {
			t.Fatal(err)
		}
		rule.ID, _ = randomID()
		rule.Peers = []string{vc.Self.ID}
		rule.Enabled = true
		a.mu.Lock()
		a.cfg.Rules = append(a.cfg.Rules, rule)
		a.syncAll()
		a.mu.Unlock()
		wait(c, func(v overview) bool { return len(v.Peers[0].Services) == 2 && v.Peers[0].Services[1].ID == rule.ID })
		q := input{Action: "original", Peer: va.Self.ID, ID: rule.ID, Name: "origin", IP: tc.ip, Port: 8443, Domain: tc.name, Enabled: true}
		bad := q
		bad.Port++
		if c.dispatch(bad).Error == "" {
			t.Fatal("stale confirmation accepted")
		}
		live := wait(c, func(v overview) bool { return v.Peers[0].Services[1].Original == "ready" })
		addr := netip.MustParseAddr(live.Peers[0].Services[1].OriginalIP)
		if (tc.name != "" && !netipc.Alias(addr)) || (tc.name == "" && addr.String() != tc.ip) {
			t.Fatal("wrong address")
		}
		dest := netip.AddrPortFrom(addr, 8443)
		conn, e := working[c].DialTCPAddrPort(dest)
		if e != nil {
			t.Fatal(e)
		}
		conn.SetDeadline(time.Now().Add(6 * time.Second))
		if _, e = conn.Write([]byte("GET / HTTP/1.1\r\n\r\n")); e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(conn)
		conn.Close()
		if e != nil || !strings.Contains(string(data), "两台设备已直连") {
			t.Fatalf("original address failed: %v", e)
		}
		do(a, input{Action: "remove", ID: rule.ID})
		wait(c, func(v overview) bool { return len(v.Peers[0].Services) == 1 && v.Access.Count == 1 })
		if c.dispatch(q).Error == "" {
			t.Fatal("revoked original service accepted")
		}
	}
	t.Logf("original IP, IPv6, per-name routing and revocation verified, relay=%v", relay)
	// Complete the desktop handshake for dynamic domains on isolated NICs.
	// The wildcard test issues the same authenticated IPC lookup as the
	// suffix resolver, without touching the test computer's DNS settings.
	for _, domain := range []string{"www.google.com", "*.google.com"} {
		v := do(a, input{Action: "save", Kind: "domain", Name: "dynamic", Domain: domain, Port: 443, Peers: []string{vc.Self.ID}})
		sid := v.Rules[len(v.Rules)-1].ID
		wait(c, func(v overview) bool { return len(v.Peers[0].Services) == 2 && v.Peers[0].Services[1].Dynamic })

		v = wait(c, func(v overview) bool { return v.Peers[0].Services[1].Original == "ready" })
		addr := v.Peers[0].Services[1].OriginalIP
		if strings.HasPrefix(domain, "*.") {
			c.mu.Lock()
			nw := c.network
			c.mu.Unlock()
			r, w := net.Pipe()
			go func() { defer w.Close(); nw.answerName(w, "docs.google.com") }()
			r.SetDeadline(time.Now().Add(5 * time.Second))
			answer, e := netipc.Read(r)
			r.Close()
			if e != nil || len(answer.Addresses) != 1 {
				t.Fatal("wildcard not installed", e)
			}
			addr = answer.Addresses[0].Addr().String()
		}
		if !netipc.Alias(netip.MustParseAddr(addr)) {
			t.Fatal("bad domain alias")
		}
		conn, e := working[c].DialTCPAddrPort(netip.AddrPortFrom(netip.MustParseAddr(addr), 443))
		if e != nil {
			t.Fatal(e)
		}
		conn.SetDeadline(time.Now().Add(6 * time.Second))
		if _, e = conn.Write([]byte("GET / HTTP/1.1\r\n\r\n")); e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(conn)
		conn.Close()
		if e != nil || !strings.Contains(string(b), "两台设备已直连") {
			t.Fatal("dynamic route failed", domain, e)
		}
		do(a, input{Action: "remove", ID: sid})
		wait(c, func(v overview) bool { return len(v.Peers[0].Services) == 1 && v.Access.Count == 1 })
		// The app drops authorization immediately. A SYN can still be
		// accepted until the independent virtual NIC acknowledges removal.
		// Require zero application bytes even in that window, then require
		// the packet path itself to close within the sync deadline.
		deadline := time.Now().Add(3 * time.Second)
		for {
			bad, e := working[c].DialTCPAddrPort(netip.AddrPortFrom(netip.MustParseAddr(addr), 443))
			if e != nil {
				break
			}
			bad.SetDeadline(deadline)
			_, _ = bad.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
			var reply [1]byte
			count, err := bad.Read(reply[:])
			bad.Close()
			if count != 0 || err == nil {
				t.Fatal("revoked alias forwarded data", domain)
			}
			if time.Now().After(deadline) {
				t.Fatal("virtual NIC did not retire alias", domain)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Logf("dynamic exact and wildcard aliases verified, relay=%v", relay)
	// Exercise an explicit local entry through the real direct/relay path.
	extra := do(a, input{Action: "save", Kind: "endpoint", IP: "localhost", Name: "loop", Port: 3000, Peers: []string{vc.Self.ID}})
	id := extra.Rules[len(extra.Rules)-1].ID
	readyExtra := func(v overview) bool {
		return len(v.Peers[0].Services) == 2 && v.Peers[0].Services[1].Route == "endpoint"
	}
	wait(c, readyExtra)
	openEntry := func() string {
		do(c, input{Action: "original", Peer: va.Self.ID, ID: id, Enabled: false})
		ev := do(c, input{Action: "entry", Peer: va.Self.ID, ID: id, Enabled: true})
		port := ev.Peers[0].Services[1].Entry
		if port == 0 {
			t.Fatal("missing local port")
		}
		return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port)).String()
	}
	assertGone := func(addr string) {
		if sock, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
			sock.Close()
			t.Fatal("entry survived withdrawal")
		}
	}
	do(c, input{Action: "check", Peer: va.Self.ID, ID: id})
	wait(c, func(v overview) bool { return readyExtra(v) && v.Peers[0].Services[1].Health == "reachable" })
	localAddr := openEntry()
	cl := http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := cl.Get("http://" + localAddr)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !strings.Contains(string(data), "两台设备已直连") {
		t.Fatal("bad entry response")
	}
	do(c, input{Action: "receive", ID: va.Self.ID, Enabled: false})
	assertGone(localAddr)
	if c.dispatch(input{Action: "entry", ID: id, Peer: va.Self.ID, Enabled: true}).Error == "" {
		t.Fatal("paused peer accepted")
	}
	do(c, input{Action: "receive", ID: va.Self.ID, Enabled: true})
	localAddr = openEntry()
	do(a, input{Action: "toggle", ID: id, Enabled: false})
	wait(c, func(v overview) bool { return len(v.Peers[0].Services) == 1 })
	assertGone(localAddr)
	do(a, input{Action: "toggle", ID: id, Enabled: true})
	wait(c, readyExtra)
	localAddr = openEntry()
	t.Logf("independent endpoint, health check, pause and revocation verified, relay=%v", relay)
	// Turning off system access must stop outbound streams even though the
	// paired transport and the reverse direction stay online.
	wait(c, func(v overview) bool { return readyExtra(v) && v.Peers[0].Services[0].Route == "ready" })
	outbound, inbound := hold(c, "two"), hold(a, "four")
	off := do(c, input{Action: "network", Enabled: false})
	if off.Access.Phase != "off" || off.Access.Count != 0 ||
		off.Peers[0].Status != "online" || off.Peers[0].Services[0].Route != "off" {
		t.Fatal("unexpected access state after disabling system access")
	}
	closed(outbound)
	assertGone(localAddr)
	if conn, err := working[c].DialTCPAddrPort(endpoint); err == nil {
		conn.Close()
		t.Fatal("new connection succeeded after disabling system access")
	}
	finish(inbound)
	read(a, "four")
	t.Logf("system access disabled, outbound closed and reverse sharing preserved, relay=%v", relay)
}
func TestSignedSignalsAndIPC(t *testing.T) {
	key, _ := randomID()
	v := signal{ID: key, Expires: 1}
	tag := auth(key, v, "")
	v.Expires++
	if tag == auth(key, v, "") || auth(key, v, "a") == auth(key, v, "b") {
		t.Fatal("unbound signal")
	}
	m, e := loadManager(filepath.Join(t.TempDir(), "cfg"), true)
	if e != nil {
		t.Fatal(e)
	}
	defer m.dispatch(input{Action: "shutdown"})
	m.mu.Lock()
	m.cfg.Peers = []trust{{device: device{ID: "peer"}, Secret: key}}
	m.mu.Unlock()
	data, _ := json.Marshal(m.dispatch(input{Action: "state"}))
	if strings.Contains(string(data), key) {
		t.Fatal("secret in IPC response")
	}
	if m.dispatch(input{Action: "save", Name: "forbidden", IP: "127.0.0.1", Port: 80, Peers: []string{"peer"}}).Error == "" {
		t.Fatal("allowed loopback")
	}
	if m.dispatch(input{Action: "save", Name: "none", IP: "10.0.0.2", Port: 80}).Error == "" {
		t.Fatal("allowed empty list")
	}
}
