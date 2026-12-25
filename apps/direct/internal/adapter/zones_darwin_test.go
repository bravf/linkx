package adapter

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScopedFiles(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "example.com")
	existing := filepath.Join(dir, "example.org")
	os.WriteFile(existing, []byte("nameserver 192.0.2.2\n"), 0644)
	ok, e := writeZones(dir, []string{"*.example.com", "*.example.org"}, 53001)
	if e == nil || !slices.Equal(ok, []string{"*.example.com"}) {
		t.Fatal(ok, e)
	}
	if b, _ := os.ReadFile(own); !strings.Contains(string(b), "port 53001") {
		t.Fatal("wrong resolver")
	}
	if _, e = writeZones(dir, nil, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(own); !os.IsNotExist(e) {
		t.Fatal("stale resolver")
	}
	if b, _ := os.ReadFile(existing); string(b) != "nameserver 192.0.2.2\n" {
		t.Fatal("another resolver was modified")
	}
}
