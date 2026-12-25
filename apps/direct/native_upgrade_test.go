//go:build linkx_et_test

package main

import (
	"linkx.local/direct/internal/easytier"
	"os"
	"strings"
	"testing"
)

func TestNativeRelayUpgrade(t *testing.T) {
	addr := os.Getenv("LINKX_TEST_LOCAL")
	if !strings.HasPrefix(addr, "http://127.0.0.1:") {
		t.Skip("requires local signaling fixture")
	}
	f := easytier.Loopback(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA"))
	if f == nil {
		t.Fatal("native library unavailable")
	}
	old := discoveryAPI
	discoveryAPI = addr + "/api/v1"
	t.Cleanup(func() { discoveryAPI = old })
	exerciseTransport(t, true, &delayedFactory{make(chan struct{}), f})
}
