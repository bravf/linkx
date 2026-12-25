// Package easytier exposes pair-scoped streams and datagram sockets to LinkX.
// Users cannot supply arbitrary virtual destinations or native configurations.
package easytier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const port = 19431

var ErrStarting = errors.New("虚拟网络正在启动")
var ErrUnavailable = errors.New("直连组件不可用")

type Engine struct {
	seedPort uint16

	coordinator bool
	foreign     string
	local       bool
	fixtureUDP  bool
	listen      uint16
}
type Pair interface {
	Connect(context.Context) (net.Conn, error)
	Close()
}
type Exchange func(context.Context) (net.Conn, error)
type Factory interface {
	Start(context.Context, bool, string, string, Exchange) (Pair, error)
}

// Supplied by the release builder. Never accept a library, peer or STUN URI
// from a connection request or from a user-writable settings file.
var librarySHA string
var loadOnce sync.Once
var loaded bool

func load(path, digest string) bool {
	if len(digest) != 64 || !filepath.IsAbs(path) {
		return false
	}
	loadOnce.Do(func() {
		b, err := os.ReadFile(path)
		if err != nil {
			return
		}
		h := sha256.Sum256(b)
		if hex.EncodeToString(h[:]) == digest {
			loaded = loadNative(path)
		}
	})
	return loaded
}
func Bundled() Factory {
	if librarySHA == "" {
		return nil
	}
	file, err := os.Executable()
	if err != nil {
		return nil
	}
	lib := filepath.Join(filepath.Dir(file), "easytier_ffi.dll")
	if runtime.GOOS == "darwin" {
		lib = filepath.Join(filepath.Dir(file), "../Resources/libeasytier_ffi.dylib")
	}
	if !load(lib, librarySHA) {
		return nil
	}
	return &Engine{}
}
func (e *Engine) config(host bool, name, secret string) (string, string, error) {
	valid := func(s string) bool {
		return len(s) == 32 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
	}
	if !valid(name) || !valid(secret) {
		return "", "", ErrUnavailable
	}
	role := 1
	if !host {
		role = 2
	}
	if e.coordinator {
		role = 3
	}
	id := fmt.Sprintf("lx-%s-%d", name, role)
	var listen, peer string
	// Omit every discovery override on real endpoints. In EasyTier an
	// explicit STUN list (even an empty one) changes IPv6 fallback too.
	var discovery, restrictions string
	if e.local || e.coordinator {
		discovery = `stun_servers = []
stun_servers_v6 = []
tcp_stun_servers = []
`
		restrictions = `enable_ipv6 = false
disable_upnp = true
disable_p2p = true
disable_tcp_hole_punching = true
disable_udp_hole_punching = true
`
	}
	link := func(p uint16) string { return fmt.Sprintf("[[peer]]\nuri = \"tcp://127.0.0.1:%d\"\n", p) }
	if e.coordinator {
		listen = `"tcp://127.0.0.1:0"`
	} else {
		if e.seedPort != 0 {
			peer = link(e.seedPort)
		}
		if e.local {
			if e.listen != 0 {
				if host {
					listen = fmt.Sprintf(`"tcp://127.0.0.1:%d"`, e.listen)
				} else {
					peer += link(e.listen)
				}
			} else if e.seedPort == 0 {
				return "", "", ErrUnavailable
			}
		} else {
			if e.seedPort == 0 {
				return "", "", ErrUnavailable
			}
			listen = `"udp://0.0.0.0:0", "tcp://0.0.0.0:0"`
		}
	}
	cfg := fmt.Sprintf(`instance_name = %q
hostname = "linkx-%d"
ipv4 = "10.144.0.%d/24"
listeners = [%s]
%s[network_identity]
network_name = "lx-%s"
network_secret = %q
%s
[secure_mode]
enabled = true
[flags]
no_tun = true
private_mode = true
relay_all_peer_rpc = false
use_smoltcp = true
enable_encryption = true
enable_exit_node = false
accept_dns = false
disable_relay_data = %t
relay_network_whitelist = ""
disable_kcp_input = true
disable_quic_input = true
p2p_only = %t
multi_thread = false
%s`, id, role, role, listen, discovery, name, secret, peer, !e.coordinator, false, restrictions)
	if e.coordinator && e.foreign != "" {
		if !valid(e.foreign) {
			return "", "", ErrUnavailable
		}
		cfg = strings.Replace(cfg, "private_mode = true", "private_mode = false", 1)
		cfg = strings.Replace(cfg, `relay_network_whitelist = ""`, `relay_network_whitelist = "lx-`+e.foreign+`"`, 1)
	}
	if e.local && e.fixtureUDP {
		cfg = strings.ReplaceAll(cfg, "tcp://127.0.0.1:", "udp://127.0.0.1:")
	}
	return id, cfg, nil
}

// Poll a newly started local instance quickly without shortening its
// overall startup budget or increasing steady-state retry frequency.
func startupPause(ctx context.Context, start time.Time) error {
	if time.Since(start) > time.Second {
		return pause(ctx)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(40 * time.Millisecond):
		return nil
	}
}
func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(250 * time.Millisecond):
		return nil
	}
}

type PacketSocket interface {
	Port() uint16
	Send([]byte, uint16) error
	Receive([]byte, uint16) (int, error)
	Close() error
}
type PacketFactory interface{ OpenPacket() (PacketSocket, error) }
