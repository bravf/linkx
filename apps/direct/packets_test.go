package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestDatagramFramesAndClose(t *testing.T) {
	a, b := net.Pipe()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { a.Close(); b.Close() })
	defer stop()
	defer a.Close()
	defer b.Close()
	peer := new(link)
	done := make(chan error, 1)
	go func() {
		w, e := peer.packetHandshake(framed{b}, false)
		if e != nil {
			done <- e
			return
		}
		defer w.Close()
		buf := make([]byte, 65535)
		for {
			n, e := w.Read(buf)
			if e != nil {
				done <- e
				return
			}
			if _, e = w.Write(buf[:n]); e != nil {
				done <- e
				return
			}
		}
	}()
	w, e := peer.packetHandshake(framed{a}, true)
	if e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 65535)
	for _, size := range []int{0, 1, 16381, 16382, 16383, 16384, 32768, netipc.PacketMax} {
		data := bytes.Repeat([]byte{byte(size + 7)}, size)
		if _, e = w.Write(data); e != nil {
			t.Fatal(size, e)
		}
		n, e := w.Read(buf)
		if e != nil || !bytes.Equal(data, buf[:n]) {
			t.Fatal(size, n, e)
		}
	}
	if _, e = w.Write(buf); e != io.ErrShortBuffer {
		t.Fatal("oversize")
	}
	w.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("mapping not released")
	}
}

func TestMixedProtocolsPermissions(t *testing.T) {
	m := &manager{loopback: true, path: filepath.Join(t.TempDir(), "data"), links: map[string]*link{}}
	for _, id := range []string{"a", "b"} {
		m.cfg.Peers = append(m.cfg.Peers, trust{device: device{ID: id, Name: id}})
	}
	var old rule
	if e := json.Unmarshal([]byte(`{"id":"old","name":"legacy","ip":"10.2.3.4","port":0,"peers":["a"],"enabled":true}`), &old); e != nil {
		t.Fatal(e)
	}
	if parts := old.parts(); len(parts) != 1 || parts[0].Protocol != "" || parts[0].ID != "old" {
		t.Fatal("old TCP rule expanded")
	}
	m.cfg.Rules = []rule{old}
	item := input{Kind: "domain", Name: "docs", Domain: "doc.example.org", Port: 80, Ports: []int{80, 443}, Protocol: "both", Peers: []string{"a"}}
	stamp := m.shareStamp()
	invalid := item
	invalid.Ports = []int{80, 80}
	if m.apply(input{Action: "batch", Stamp: stamp, Items: []input{item, invalid}}) == nil || m.shareStamp() != stamp {
		t.Fatal("partial batch")
	}
	q := input{Action: "batch", Stamp: stamp, Items: []input{item}}
	if err := m.apply(q); err != nil {
		t.Fatal(err)
	}
	if m.apply(q) == nil {
		t.Fatal("accepted stale revision")
	}
	l := m.newLink(false, "", "", "a")
	defer l.stop()
	l.online = true
	l.scopes = true
	l.domains = true
	l.endpoints = true
	m.links["a"] = l
	m.syncAll()
	if len(l.grants) != 3 {
		t.Fatal("legacy peer", len(l.grants))
	}
	l.packets = true
	m.syncAll()
	if len(l.grants) != 5 {
		t.Fatal("missing unique grant", len(l.grants))
	}
	grants := l.grants
	r := m.cfg.Rules[1]
	for _, q := range []input{{Action: "permissions", ID: "b", Selection: []string{r.ID}}, {Action: "permissions", ID: "a", Selection: []string{"old"}}} {
		q.Stamp = m.shareStamp()
		if e := m.apply(q); e != nil {
			t.Fatal(e)
		}
	}
	for id, g := range grants {
		if (g.ctx.Err() == nil) != (id == "old") {
			t.Fatal("wrong grant lifetime", id)
		}
	}
	if len(m.cfg.Rules[1].Peers) != 1 || m.cfg.Rules[1].Peers[0] != "b" {
		t.Fatal("copy")
	}
	old.Protocol = "both"
	old.Ping = true
	if len(old.parts()) != 3 {
		t.Fatal("missing ping")
	}
	old.Protocol = "invalid"
	if len(old.parts()) != 0 {
		t.Fatal("unknown protocol")
	}
}
func TestProtocolPrecedence(t *testing.T) {
	a := netip.MustParseAddrPort("10.3.4.5:443")
	m := &manager{links: map[string]*link{}}
	for _, id := range []string{"tcp", "udp", "ping"} {
		l := m.newLink(false, "", "", id)
		defer l.stop()
		l.online = true
		m.links[id] = l
		m.cfg.Peers = append(m.cfg.Peers, trust{device: device{ID: id}})
		s := service{IP: "10.3.4.5", ID: id, Name: id}
		if id != "tcp" {
			s.Protocol = id
		}
		if id == "udp" {
			s.Port = 443
		}
		l.remote = []service{s}
	}
	table := m.desired(nil)
	if len(table) != 3 || table.lookup(a).svc.ID != "tcp" || table.match(a, nil, "udp").svc.ID != "udp" || table.match(netip.AddrPortFrom(a.Addr(), 1), nil, "ping").svc.ID != "ping" {
		t.Fatal("wrong device for protocol")
	}
	if !table[:1].localFor(a, nil, "udp") {
		t.Fatal("unmatched UDP must remain local")
	}
	local := []netip.Prefix{netip.MustParsePrefix("10.3.4.0/24")}
	if len(m.desired(local)) != 0 {
		t.Fatal("local rank")
	}
	m.cfg.LocalRank = 2
	if len(m.desired(local)) != 2 {
		t.Fatal("remote rank")
	}
}
func TestWakeRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &manager{links: map[string]*link{}}
		l := m.newLink(false, "", "", "p")
		m.links["p"] = l
		l.online = true
		defer l.stop()
		m.mu.Lock()
		l.checkWake(time.Now())
		m.mu.Unlock()
		time.Sleep(2 * time.Second)
		if len(l.queue) != 1 {
			t.Fatal("heartbeat retry")
		}
		m.mu.Lock()
		l.checkWake(time.Now())
		m.mu.Unlock()
		time.Sleep(3 * time.Second)
		if l.ctx.Err() != nil {
			t.Fatal("stale timer")
		}
		m.mu.Lock()
		l.lastPong = time.Now()
		m.mu.Unlock()
		time.Sleep(2 * time.Second)
		if l.ctx.Err() != nil {
			t.Fatal("closed responsive peer")
		}
		m.mu.Lock()
		l.checkWake(time.Now())
		m.mu.Unlock()
		time.Sleep(5 * time.Second)
		if l.ctx.Err() == nil {
			t.Fatal("dead peer not recycled")
		}
	})
}
func TestLocalEcho(t *testing.T) {
	if !echoTarget(t.Context(), target{source: netip.MustParsePrefix("127.0.0.1/32"), addr: netip.MustParseAddrPort("127.0.0.1:1")}) {
		t.Fatal("no local echo response")
	}
}

func TestPacketIdleRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		c, d := net.Pipe()
		defer d.Close()
		stop := make(chan struct{})
		go func() { pumpPackets(t.Context(), a, c, nil); close(stop) }()
		time.Sleep(netipc.PacketIdle + time.Second)
		synctest.Wait()
		select {
		case <-stop:
		default:
			t.Fatal("idle mapping leaked")
		}
	})
}
