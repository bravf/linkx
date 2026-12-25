//go:build linkx_et_test && cgo && (darwin || windows)

package main

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	et "linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/servicequic"
	"linkx.local/direct/internal/transportlab"
)

// Drive the real entry, grant, compression and revocation over EasyTier. The
// optional baseline run uses the same traffic and deliberately reports errors.
func TestNativeLossyPage(t *testing.T) {
	path, sha := os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA")
	if path == "" {
		t.Skip("needs native library")
	}
	ctx, end := context.WithTimeout(t.Context(), 45*time.Second)
	defer end()
	seed := 11
	if value := os.Getenv("LINKX_PAGE_SEED"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil {
			t.Fatal(err)
		}
		seed = n
	}
	hostPort, visitPort, loss, stats := transportlab.DatagramPath(t, seed, 24)
	name, _ := randomID()
	key, _ := randomID()
	open := func(host bool, port uint16) et.Pair {
		pair, err := et.Local(true, ctx, path, sha, name, key, host, port)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pair.Close)
		return pair
	}
	host, visitor := open(true, hostPort), open(false, visitPort)
	mode := "quic"
	if os.Getenv("LINKX_PAGE_BASELINE") == "1" {
		mode = "old-host"
	}
	a, b := negotiatedOver(t, mode, visitor, host, &localDatagrams{})
	_, isQUIC := a.(*servicequic.Session)
	if isQUIC != (mode == "quic") {
		t.Fatal("unexpected carrier")
	}
	loss(40)
	defer func() {
		loss(-1)
		drops, eligible, fail := stats()
		t.Logf("carrier=%s injected=%d eligible=%d simulatorErrors=%d", mode, drops, eligible, fail)
		if fail != 0 || drops == 0 || et.Route(host) != "direct" || et.Route(visitor) != "direct" {
			t.Error("fixture not exercised")
		}
	}()
	exercisePage(t, a, b, 1<<20)
}
