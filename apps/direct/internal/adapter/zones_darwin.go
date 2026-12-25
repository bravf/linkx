package adapter

import (
	"context"
	"errors"
	"fmt"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const zonePort = 0
const zoneMarker = "# LinkX scoped DNS v1\n"

func lookupApex(name string) ([]netip.Addr, error) {
	// PreferGo with a custom dialer reads the primary resolv.conf servers,
	// avoiding recursion through the suffix resolver installed by this process.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r := net.Resolver{PreferGo: true, Dial: (&net.Dialer{}).DialContext}
	return r.LookupNetIP(ctx, "ip", name+".")
}
func syncZones(want []string, port int) ([]string, error) {
	return writeZones("/private/etc/resolver", want, port)
}
func writeZones(dir string, want []string, port int) ([]string, error) {
	errConflict := errors.New("已有同名解析设置，未覆盖")
	if len(want) > 0 {
		if e := os.MkdirAll(dir, 0755); e != nil {
			return nil, e
		}
	}
	st, e := os.Lstat(dir)
	if os.IsNotExist(e) && len(want) == 0 {
		return nil, nil
	}
	if e != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 {
		return nil, errConflict
	}
	files, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	content := fmt.Sprintf("%snameserver 127.0.0.1\nport %d\ntimeout 4\n", zoneMarker, port)
	for _, f := range files {
		if !f.Type().IsRegular() || !netipc.ValidPattern("*."+f.Name()) {
			continue
		}
		path := filepath.Join(dir, f.Name())
		b, e := os.ReadFile(path)
		var prior int
		const format = zoneMarker + "nameserver 127.0.0.1\nport %d\ntimeout 4\n"
		if _, err := fmt.Sscanf(string(b), format, &prior); e != nil || err != nil || prior <= 0 || prior > 65535 || string(b) != fmt.Sprintf(format, prior) {
			continue
		}
		if !slices.Contains(want, "*."+f.Name()) || string(b) != content {
			if e = os.Remove(path); e != nil {
				return nil, e
			}
		}
	}
	var applied []string
	var warning error
	for _, p := range want {
		if !netipc.ValidPattern(p) || !strings.HasPrefix(p, "*.") {
			return nil, errConflict
		}
		path := filepath.Join(dir, p[2:])
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if e != nil {
			st, e := os.Lstat(path)
			if e != nil || !st.Mode().IsRegular() {
				warning = errConflict
				continue
			}
			b, e := os.ReadFile(path)
			if e != nil || string(b) != content {
				warning = errConflict
				continue
			}
		} else {
			_, e = f.WriteString(content)
			ce := f.Close()
			if e != nil || ce != nil {
				os.Remove(path)
				warning = errConflict
				continue
			}
		}
		applied = append(applied, p)
	}
	return applied, warning
}
