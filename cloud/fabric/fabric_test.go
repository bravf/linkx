package fabric

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	d "linkx.local/cloud/directory"
)

func register(t *testing.T, db *d.Store) Identity {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	q := d.Command{Self: d.Card{ID: d.Encode(pub[:24]), Verify: d.Encode(pub), Box: d.Encode(pub), Name: "test"}, Action: "sync", At: time.Now().Unix()}
	q.Sign(key)
	body, _ := json.Marshal(q)
	w := httptest.NewRecorder()
	db.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/devices", bytes.NewReader(body)))
	var res d.Response
	if json.Unmarshal(w.Body.Bytes(), &res) != nil || !d.ValidNumber(res.Number) {
		t.Fatal("registration")
	}
	return Identity{q.Self.ID, res.Number, key}
}

func TestControlAuthentication(t *testing.T) {
	db, _ := d.New("")
	keys := httptest.NewServer(PublicKeys(db))
	defer keys.Close()
	h := NewHub(LocalRegistry(keys.URL))
	srv := httptest.NewServer(h)
	defer srv.Close()
	a, b := register(t, db), register(t, db)
	bad := a
	bad.Key = b.Key
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if c, e := Dial(ctx, srv.URL, Control, bad, "", ""); e == nil {
		c.CloseNow()
		t.Fatal("wrong key accepted")
	}
	ca, e := Dial(ctx, srv.URL, Control, a, "", "")
	if e != nil {
		t.Fatal(e)
	}
	defer ca.CloseNow()
	cb, e := Dial(ctx, srv.URL, Control, b, "", "")
	if e != nil {
		t.Fatal(e)
	}
	defer cb.CloseNow()
	if e = Write(ctx, ca, Frame{Peer: b.ID, Epoch: a.ID, Cert: "a", Proof: a.ID}); e != nil {
		t.Fatal(e)
	}
	if e = Write(ctx, cb, Frame{Peer: a.ID, Epoch: b.ID, Cert: "b", Proof: b.ID}); e != nil {
		t.Fatal(e)
	}
	if f, e := Read(ctx, cb); e != nil || f.Peer != a.ID || f.Cert != "a" {
		t.Fatal("missing initiator")
	}
	if f, e := Read(ctx, ca); e != nil || f.Peer != b.ID || f.Cert != "b" {
		t.Fatal("missing responder")
	}
	if e = Write(ctx, ca, Frame{Peer: b.ID, Epoch: a.ID, Forget: true}); e != nil {
		t.Fatal(e)
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		h.mu.Lock()
		removed := h.clients[a.ID] != nil && len(h.clients[a.ID].watch) == 0
		h.mu.Unlock()
		if removed {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("subscription leaked")
}

func TestRoomAdmissionAndBudget(t *testing.T) {
	g := NewGateway(nil, nil)
	q := Login{ID: "a", Peer: "b", Network: "ab"}
	v, i := g.join(q)
	if v == nil {
		t.Fatal("join")
	}
	defer g.leave(q, v, i)
	for _, wrong := range []Login{q, {ID: "a", Peer: "c", Network: "ab"}, {ID: "c", Peer: "a", Network: "ab"}} {
		if r, _ := g.join(wrong); r != nil {
			t.Fatal("unexpected member")
		}
	}
	if v.addr != "" || len(g.active) != 0 {
		t.Fatal("premature allocation")
	}
	if g.limit.Limit() != 1<<20 || g.limit.Burst() != 64<<10 {
		t.Fatal("global budget changed")
	}
}

func TestIsolatedSeedProcesses(t *testing.T) {
	binary := os.Getenv("LINKX_LINUX_SEED")
	if binary == "" {
		t.Skip("opt in on Linux")
	}
	ctx, end := context.WithTimeout(context.Background(), 90*time.Second)
	defer end()
	factory := NativeCore(binary)
	var listeners []string
	for i := 0; i < 32; i++ {
		var name [24]byte
		rand.Read(name[:])
		addr, stop, e := factory(ctx, d.Encode(name[:]))
		if e != nil {
			t.Fatalf("node %d: %v", i, e)
		}
		listeners = append(listeners, addr)
		defer stop()
		if !strings.HasPrefix(addr, "127.0.0.1:") {
			t.Fatal("not loopback")
		}
	}
	time.Sleep(2 * time.Second)
	for _, addr := range listeners {
		c, e := net.DialTimeout("tcp4", addr, time.Second)
		if e != nil {
			t.Fatal("native listener lost", e)
		}
		c.Close()
	}
	t.Log("live loopback listeners", len(listeners))
	for _, file := range []string{"memory.current", "pids.current", "memory.swap.current", "memory.events", "memory.stat"} {
		group, e := os.ReadFile("/proc/self/cgroup")
		if e != nil {
			continue
		}
		path := "/sys/fs/cgroup" + strings.TrimSpace(strings.TrimPrefix(string(group), "0::")) + "/" + file
		if v, e := os.ReadFile(path); e == nil {
			if file == "memory.stat" {
				v = v[:min(len(v), 160)]
			}
			t.Log(file, strings.TrimSpace(string(v)))
		}
	}
}
