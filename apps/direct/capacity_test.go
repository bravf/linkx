//go:build linkx_et_test && cgo && (darwin || windows)

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"linkx.local/cloud/directory"
	"linkx.local/cloud/fabric"
	"linkx.local/direct/internal/easytier"
)

// Run against temporary identities and private loopback listeners only.
// This is a simultaneous cold-start check, not a WAN or endurance benchmark.
func TestColdFanIn(t *testing.T) {
	if os.Getenv("LINKX_CAPACITY") != "1" {
		t.Skip("opt in with LINKX_CAPACITY=1")
	}
	core := os.Getenv("LINKX_TEST_CORE")
	if core == "" {
		t.Fatal("set LINKX_TEST_CORE")
	}
	lib := easytier.Loopback(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA"))
	if lib == nil {
		t.Fatal("native library")
	}
	db, _ := directory.New("")
	keys := httptest.NewServer(fabric.PublicKeys(db))
	defer keys.Close()
	mux := http.NewServeMux()
	mux.Handle("/devices", db)
	hub := fabric.NewHub(db)
	mux.Handle("/control", hub)
	mode := os.Getenv("LINKX_LOAD")
	coreFactory := supervisedCore(t)
	if mode == "saturated-retry" {
		// Refuse the entire first room of visitor 33, including reconnects.
		real := coreFactory
		var mu sync.Mutex
		rooms := map[string]int{}
		coreFactory = func(ctx context.Context, name string) (string, func(), error) {
			mu.Lock()
			if rooms[name] == 0 {
				rooms[name] = len(rooms) + 1
			}
			blocked := rooms[name] == 33
			mu.Unlock()
			if blocked {
				return "", nil, net.ErrClosed
			}
			return real(ctx, name)
		}
	}
	gateway := fabric.NewGateway(fabric.LocalRegistry(keys.URL), coreFactory)
	mux.Handle("/seed", gateway)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	root := t.TempDir()
	makeClient := func(i int) *manager {
		direct := mode == "warm-direct" || mode == "busy" || mode == "idle-direct" || (mode == "mixed" && i%2 == 0)
		m, e := loadManagerWithEngine(filepath.Join(root, fmt.Sprintf("dev%d", i)), true, &easytier.RoutedFixture{LoopbackFactory: lib, Direct: direct})
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { m.dispatch(input{Action: "shutdown"}) })
		m.mu.Lock()
		m.api = srv.URL
		m.mail.url = srv.URL + "/devices"
		m.cfg.Self.Name = fmt.Sprintf("d%d", i)
		m.mu.Unlock()
		if v := m.dispatch(input{Action: "syncdevices"}); v.Error != "" || v.Self.Number == "" {
			t.Fatal("registration", v.Error)
		}
		return m
	}
	host := makeClient(0)
	const online, active, streams = 100, 30, 6
	visitors := make([]*manager, online)
	for i := range visitors {
		visitors[i] = makeClient(i + 1)
	}
	id, _ := randomID()
	r := rule{service: service{ID: id, Name: "fixture", IP: "172.29.251.109", Port: 8080}, Enabled: true}
	host.mu.Lock()
	for _, m := range visitors {
		secret, _ := randomID()
		m.mu.Lock()
		host.cfg.Peers = append(host.cfg.Peers, trust{device: m.cfg.Self, Secret: secret, Host: true})
		m.cfg.Peers = []trust{{device: host.cfg.Self, Secret: secret}}
		r.Peers = append(r.Peers, m.cfg.Self.ID)
		m.mu.Unlock()
	}
	host.cfg.Rules = []rule{r}
	start := time.Now()
	for _, p := range host.cfg.Peers {
		host.start(p)
	}
	host.mu.Unlock()
	for _, m := range visitors {
		m.mu.Lock()
		m.start(m.cfg.Peers[0])
		m.mu.Unlock()
	}
	ready := func() int {
		n := 0
		for _, m := range visitors {
			m.mu.Lock()
			l := m.links[m.cfg.Peers[0].ID]
			if l != nil && l.admitting(time.Now()) && len(l.remote) == 1 {
				n++
			}
			m.mu.Unlock()
		}
		return n
	}
	for ready() < online && time.Since(start) < 60*time.Second {
		time.Sleep(100 * time.Millisecond)
	}
	if n := ready(); n != online {
		t.Fatalf("only %d online", n)
	}
	t.Logf("synced %d independent identities in %v", online, time.Since(start))
	switch mode {
	case "queued":
		checkQueuedPage(t, host, visitors[0])
		return
	case "crowd":
		checkWarmCrowd(t, visitors, ready)
		return
	case "saturated", "saturated-retry":
		checkWarmPressure(t, host, visitors, mode == "saturated-retry")
		return
	case "warm", "warm-direct":
		checkWarmDirections(t, host, visitors[:10], mode == "warm-direct")
		return
	case "idle", "idle-direct", "online", "busy", "mixed", "smoke":
		count := 30
		if mode == "idle" || mode == "idle-direct" {
			count = 1
		}
		for _, v := range visitors[:count] {
			installTestRoutes(t, v, 1)
		}
		awaitWarm(t, host, visitors[:count], false)
	}
	if mode != "" {
		if mode == "idle" || mode == "idle-direct" {
			checkIdleReopen(t, host, visitors[0], ready, mode == "idle-direct")
			return
		}
		if mode == "cycles" {
			cycleOnline(t, host, visitors, ready)
			return
		}
		soak(t, mode, host, visitors, ready)
		return
	}
	start = time.Now()
	var wg sync.WaitGroup
	var completed atomic.Int32
	for _, m := range visitors[:active] {
		m.mu.Lock()
		l := m.links[m.cfg.Peers[0].ID]
		s := l.remote[0]
		m.mu.Unlock()
		for range streams {
			wg.Go(func() {
				ctx, end := context.WithTimeout(context.Background(), 45*time.Second)
				defer end()
				client, proxy := net.Pipe()
				defer client.Close()
				client.SetDeadline(time.Now().Add(45 * time.Second))
				if !l.reserve() {
					t.Error("admission")
					return
				}
				go l.dial(ctx, s, netip.AddrPort{}, proxy)
				if _, e := io.WriteString(client, "GET / HTTP/1.1\r\n\r\n"); e != nil {
					return
				}
				data, e := io.ReadAll(client)
				if e == nil && strings.Contains(string(data), demoPage) {
					completed.Add(1)
				}
			})
		}
	}
	wg.Wait()
	host.mu.Lock()
	count := 0
	for _, l := range host.links {
		if l.inbound != nil && l.inbound.mux != nil {
			count++
		}
	}
	host.mu.Unlock()
	t.Logf("forced relay: %d active networks, %d/%d complete responses, %d still online after %v", count, completed.Load(), active*streams, ready(), time.Since(start))
	if count != active || int(completed.Load()) != active*streams || ready() != online {
		t.Fail()
	}

	if os.Getenv("LINKX_PRESSURE") == "1" {
		// At least one direction must wait for a real, idle room to leave.
		for _, v := range visitors[active : active+3] {
			wg.Go(func() {
				if _, _, err := loadRequest(v, false); err != nil {
					t.Error("over-capacity recovery", err)
				}
			})
		}
		wg.Wait()
		if ready() != online {
			t.Fatal("lost control under pressure")
		}
		if _, _, err := loadRequest(visitors[0], false); err != nil {
			t.Fatal("reopening earlier room", err)
		}
		t.Log("33 directions requested; queued and earlier visits completed")
	}
}
