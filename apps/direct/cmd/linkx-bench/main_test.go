//go:build linkx_et_test && cgo && (darwin || windows)

package main

import (
	"context"
	"linkx.local/direct/internal/easytier"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	if os.Getenv("LINKX_TEST_ET_LIBRARY") == "" {
		t.Skip("local library required")
	}
	f := easytier.Loopback(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA"))
	if f == nil {
		t.Fatal("native library")
	}
	s := &server{factory: f, ip: "127.0.0.1", done: make(chan error, 1)}
	h := httptest.NewServer(http.HandlerFunc(s.handle))
	defer h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	if err := client(ctx, f, h.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-s.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestSessionGuard(t *testing.T) {
	s := &server{ip: "127.0.0.1"}
	for _, tt := range []struct {
		path, ip, origin, version string
		status                    int
	}{
		{"/session", "192.0.2.5:5000", "", version, 403},
		{"/session", "127.0.0.1:5000", "https://example.org", version, 403},
		{"/session", "127.0.0.1:5000", "", "1", 400},
		{"/lane/1", "127.0.0.1:5000", "", version, 403},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", tt.path, nil)
		r.RemoteAddr = tt.ip
		r.Header.Set("Origin", tt.origin)
		r.Header.Set("X-LinkX-Bench", tt.version)
		s.handle(w, r)
		if w.Code != tt.status || s.session != "" {
			t.Fatalf("unexpected status %v", w.Code)
		}
	}
}
func TestBalancedSchedule(t *testing.T) {
	counts := map[stage]int{}
	for i, x := range schedule {
		if x != schedule[len(schedule)-1-i] {
			t.Fatal("not balanced")
		}
		counts[x]++
	}
	for _, mode := range []string{"LX", "ET"} {
		for _, n := range []int{1, 4} {
			if counts[stage{mode, n}] != 2 {
				t.Fatalf("bad sample count for %s %d", mode, n)
			}
		}
	}
	if len(schedule)*total*2 != 256<<20 {
		t.Fatal("traffic budget")
	}
}
