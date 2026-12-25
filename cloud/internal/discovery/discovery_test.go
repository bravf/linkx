package discovery

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"linkx.local/cloud/internal/identity"
)

func TestDiscoveryRequiresSeparatePeerAndMacIdentities(t *testing.T) {
	dir := t.TempDir()
	for _, role := range []string{identity.Mac, identity.Peer, identity.Discovery} {
		if err := identity.Generate(dir, role); err != nil {
			t.Fatal(err)
		}
	}
	serverTLS, err := identity.Config(dir, dir, identity.Discovery, true, identity.Mac, identity.Peer)
	if err != nil {
		t.Fatal(err)
	}
	registry := &Registry{PublicIP: netip.MustParseAddr("203.0.113.4")}
	server := httptest.NewUnstartedServer(registry)
	server.TLS = serverTLS
	server.StartTLS()
	defer server.Close()
	clientFor := func(role string) *http.Client {
		cfg, e := identity.Config(dir, dir, role, false, identity.Discovery)
		if e != nil {
			t.Fatal(e)
		}
		return &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, Proxy: nil}, Timeout: time.Second}
	}
	mac, peer := clientFor(identity.Mac), clientFor(identity.Peer)
	endpoint := server.URL + Path
	res, err := mac.Get(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unregistered lookup=%s", res.Status)
	}
	req, err := http.NewRequest(http.MethodPut, endpoint, bytes.NewBufferString("4567"))
	if err != nil {
		t.Fatal(err)
	}
	res, err = mac.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("Mac address write=%s", res.Status)
	}
	req, err = http.NewRequest(http.MethodPut, endpoint, bytes.NewBufferString("4567"))
	if err != nil {
		t.Fatal(err)
	}
	res, err = peer.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("peer registration=%s", res.Status)
	}
	res, err = mac.Get(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got Lease
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&got) != nil {
		t.Fatal("Mac could not read registered peer")
	}
	if got.Endpoint != netip.MustParseAddrPort("203.0.113.4:4567") || !got.Valid(registry.PublicIP, time.Now()) {
		t.Fatalf("unexpected lease: %+v", got)
	}
}

func TestCertificateKeysAreLocalExclusiveAndNamesArePinned(t *testing.T) {
	dir := t.TempDir()
	if err := identity.Generate(dir, identity.Mac); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "mac.key"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("private key permissions %o", info.Mode().Perm())
	}
	if err = identity.Generate(dir, identity.Mac); err == nil {
		t.Fatal("existing private key overwritten")
	}
	if _, err = identity.Config(dir, dir, identity.Mac, false, identity.Discovery); err == nil {
		t.Fatal("unprovisioned identity accepted an unknown server")
	}
}
