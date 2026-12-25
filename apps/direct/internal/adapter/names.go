package adapter

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"linkx.local/direct/internal/netipc"
)

// A name can only resolve to an isolated LinkX address. The network helper
// never accepts arbitrary hosts-file content or an output path from IPC.
type nameWriter interface {
	SyncNames(map[string]netip.Addr) (map[string]bool, error)
}

const marker = "# LinkX managed v1"

func managedLine(raw string) bool {
	ip, rest, ok := strings.Cut(raw, "\t")
	if !ok {
		return false
	}
	name, tag, ok := strings.Cut(rest, "\t")
	addr, err := netip.ParseAddr(ip)
	return ok && tag == marker && err == nil && netipc.Alias(addr) && netipc.ValidName(name)
}
func editNames(old []byte, requested map[string]netip.Addr) ([]byte, map[string]bool, error) {
	if bytes.IndexByte(old, 0) >= 0 {
		return nil, nil, errors.New("hosts 文件编码不受支持")
	}
	allowed := make(map[string]bool)
	for name, ip := range requested {
		if !netipc.ValidName(name) || !netipc.Alias(ip) {
			return nil, nil, errors.New("域名映射无效")
		}
		allowed[name] = true
	}
	// Preserve the original BOM and final line ending byte-for-byte.
	bom := []byte{0xef, 0xbb, 0xbf}
	hasBOM := bytes.HasPrefix(old, bom)
	old = bytes.TrimPrefix(old, bom)
	var buf bytes.Buffer
	newline := "\n"
	if bytes.Contains(old, []byte("\r\n")) {
		newline = "\r\n"
	}
	for _, line := range bytes.SplitAfter(old, []byte("\n")) {
		raw := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
		if managedLine(raw) {
			continue
		}
		buf.Write(line)
		text, _, _ := strings.Cut(raw, "#")
		fields := strings.Fields(text)
		if len(fields) > 1 {
			for _, f := range fields[1:] {
				delete(allowed, strings.ToLower(strings.TrimSuffix(f, ".")))
			}
		}
	}
	var names []string
	for name := range allowed {
		names = append(names, name)
	}
	sort.Strings(names)
	var result bytes.Buffer
	if hasBOM {
		result.Write(bom)
	}
	for _, name := range names {
		fmt.Fprintf(&result, "%s\t%s\t%s%s", requested[name], name, marker, newline)
	}
	result.Write(buf.Bytes())
	return result.Bytes(), allowed, nil
}
func writeNames(path string, requested map[string]netip.Addr) (map[string]bool, error) {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return nil, errors.New("无法安全读取 hosts 文件")
	}
	old, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	data, ok, e := editNames(old, requested)
	if e != nil {
		return nil, e
	}
	if !bytes.Equal(data, old) {
		f, e := os.CreateTemp(filepath.Dir(path), ".linkx-hosts-*")
		if e != nil {
			return nil, e
		}
		defer os.Remove(f.Name())
		if _, e = f.Write(data); e == nil {
			e = f.Chmod(info.Mode().Perm())
		}
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e != nil {
			return nil, e
		}
		if ce != nil {
			return nil, ce
		}
		cur, e := os.Lstat(path)
		if e != nil || !os.SameFile(info, cur) || info.Mode() != cur.Mode() {
			return nil, errors.New("hosts 文件已变更")
		}
		chk, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(chk, old) {
			return nil, errors.New("hosts 文件已变更")
		}
		if e = replaceNames(path, f.Name()); e != nil {
			return nil, e
		}
	}
	if len(ok) != len(requested) {
		return ok, errors.New("本机 hosts 已有同名记录，已保留原设置")
	}
	return ok, nil
}
func (r *router) publishNames(active []netipc.Scope) []netipc.Scope {
	writer, ok := r.dev.(nameWriter)
	requested := make(map[string]netip.Addr)
	for _, s := range active {
		if s.Name != "" && !s.Wildcard {
			requested[s.Name] = s.Prefix.Addr()
		}
	}
	if len(requested) == 0 && !r.namesDirty {
		return active
	}
	r.namesDirty = true
	var applied map[string]bool
	var e error
	if ok {
		applied, e = writer.SyncNames(requested)
	} else {
		e = errors.New("网络组件不支持域名接入")
	}
	if e != nil {
		r.warning = "域名映射未完全同步，请检查 hosts 权限或同名记录。将自动重试"
	} else {
		r.namesDirty = len(requested) > 0
	}
	out := active[:0]
	for _, s := range active {
		if s.Name == "" || s.Wildcard || applied[s.Name] {
			out = append(out, s)
		}
	}
	return out
}
