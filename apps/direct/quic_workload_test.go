package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Two actual endpoint proxies and the normal grant path. All addresses are
// loopback and neither the listener nor the origin require a system route.
func TestQUICPageAndLongConnection(t *testing.T) {
	client, server := negotiatedPair(t, "quic")
	exercisePage(t, client, server, 4<<20)
}
func exercisePage(t *testing.T, visitor, host serviceSession, size int) {
	script := bytes.Repeat([]byte("export const marker = 'linkx';\n"), 4800)
	binary := make([]byte, size)
	rand.Read(binary)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ws":
			c, e := websocket.Accept(w, r, nil)
			if e != nil {
				return
			}
			defer c.CloseNow()
			for {
				kind, b, err := c.Read(r.Context())
				if err != nil {
					return
				}
				if c.Write(r.Context(), kind, b) != nil {
					return
				}
			}
		case "/upload":
			data, err := io.ReadAll(io.LimitReader(r.Body, int64(len(binary)+1)))
			if err != nil || !bytes.Equal(data, binary) {
				w.WriteHeader(400)
				return
			}
			w.WriteHeader(204)
		case "/download":
			w.Write(binary)
		default:
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("Cache-Control", "public")
			w.Header().Set("Content-Length", fmt.Sprint(len(script)))
			w.Write(script)
		}
	}))
	defer srv.Close()
	a, b := &manager{path: filepath.Join(t.TempDir(), "a")}, &manager{path: filepath.Join(t.TempDir(), "b")}
	a.cfg.Peers = []trust{{device: device{ID: "b"}}}
	b.cfg.Peers = []trust{{device: device{ID: "a"}}}
	ab, ba := a.newLink(false, "", "b"), b.newLink(true, "", "a")
	defer ab.cancel()
	defer ba.cancel()
	a.links = map[string]*link{"b": ab}
	b.links = map[string]*link{"a": ba}
	ab.online, ba.online = true, true
	out, in := ab.newDemand(false, "test"), ba.newDemand(true, "test")
	out.mux, in.mux = visitor, host
	close(out.ready)
	close(in.ready)
	go in.accept()
	a.network = &network{ctx: ab.ctx, m: a, ready: true}
	defer func() { a.mu.Lock(); defer a.mu.Unlock(); a.network.closeEntries() }()
	v := b.dispatch(input{Action: "save", Kind: "endpoint", Name: "web", IP: "127.0.0.1", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Peers: []string{"a"}})
	if v.Error != "" {
		t.Fatal(v.Error)
	}
	select {
	case msg := <-ba.queue:
		if err := ab.receive(msg, false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("no grant")
	}
	id := v.Rules[0].ID
	entry := a.dispatch(input{Action: "entry", Peer: "b", ID: id, Enabled: true})
	if entry.Error != "" {
		t.Fatal(entry.Error)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", entry.Peers[0].Services[0].Entry)
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true}}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://"+addr+"/ws", &websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	var wg sync.WaitGroup
	start := make(chan struct{})
	var elapsed [50]time.Duration
	var echo []time.Duration
	var began time.Time
	for i := range 50 {
		wg.Go(func() {
			<-start
			var r *http.Response
			var e error
			expected := script
			switch i {
			case 0:
				r, e = client.Post("http://"+addr+"/upload", "application/octet-stream", bytes.NewReader(binary))
				expected = nil
			case 1:
				r, e = client.Get("http://" + addr + "/download")
				expected = binary
			default:
				r, e = client.Get(fmt.Sprintf("http://%s/module-%d.js", addr, i))
			}
			if e != nil {
				t.Error(i, e)
				return
			}
			defer r.Body.Close()
			got, e := io.ReadAll(r.Body)
			if e != nil || !bytes.Equal(got, expected) || (i == 0 && r.StatusCode != 204) || (i > 0 && r.StatusCode != 200) {
				t.Errorf("resource %d status=%d bytes=%d err=%v", i, r.StatusCode, len(got), e)
				return
			}
			elapsed[i] = time.Since(began)
		})
	}
	began = time.Now()
	close(start)
	for i := range 100 {
		sent := time.Now()
		b := []byte(fmt.Sprintf("echo-%d", i))
		if err := ws.Write(ctx, websocket.MessageBinary, b); err != nil {
			t.Error(err)
			break
		}
		_, data, err := ws.Read(ctx)
		if err != nil || !bytes.Equal(data, b) {
			t.Error("websocket", i, err)
			break
		}
		echo = append(echo, time.Since(sent))
	}
	wg.Wait()
	modules := slices.DeleteFunc(elapsed[2:], func(d time.Duration) bool { return d == 0 })
	slices.Sort(modules)
	slices.Sort(echo)
	if len(modules) > 0 && len(echo) > 0 {
		t.Logf("PAGE modules=%d modules_ms=%d websocket=%d echo_p95_ms=%d upload_ms=%d download_ms=%d", len(modules), modules[len(modules)-1].Milliseconds(), len(echo), echo[(len(echo)*95-1)/100].Milliseconds(), elapsed[0].Milliseconds(), elapsed[1].Milliseconds())
	}
	t.Logf("page, upload, download and websocket completed in %s, failed opens=%d", time.Since(began), ab.perf.failures.Load())
	if ab.saved.Load() == 0 {
		t.Fatal("static compression inactive")
	}
	if v := b.dispatch(input{Action: "toggle", ID: id, Enabled: false}); v.Error != "" {
		t.Fatal(v.Error)
	}
	limit, end := context.WithTimeout(ctx, 3*time.Second)
	defer end()
	if _, _, err := ws.Read(limit); err == nil || limit.Err() != nil {
		t.Fatal("active socket not revoked", err)
	}
}
