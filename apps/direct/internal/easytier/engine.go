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

	"github.com/google/uuid"
)

const port = 19431

// These slots bind only inside the pair's private, user-space network.
// There is no host listener and callers cannot supply a destination.
const DataLanes = 6

type LaneConnector interface {
	ConnectLane(context.Context, int) (net.Conn, error)
}

var ErrUnavailable = errors.New("直连组件不可用")

type Engine struct {
	seedPort    uint16
	seedID      uuid.UUID
	coordinator bool
	local       bool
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
	var listen, stun, tcpStun, peer, instanceID string
	local := e.local || e.coordinator
	link := func(p uint16) string { return fmt.Sprintf("[[peer]]\nuri = \"tcp://127.0.0.1:%d\"\n", p) }
	if e.coordinator {
		if e.seedID != uuid.Nil {
			instanceID = fmt.Sprintf("instance_id = %q\n", e.seedID.String())
		}
		listen = `"tcp://127.0.0.1:0"`
	} else {
		if host && e.seedID != uuid.Nil {
			peer = fmt.Sprintf("[[peer]]\nuri = \"ring://%s\"\n", e.seedID)
		} else if e.seedPort != 0 {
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
			stun = fmt.Sprintf("%q, %q", LinkXSTUN, CloudflareSTUN)
			tcpStun = fmt.Sprintf("%q, %q, %q", LinkXSTUN, CloudflareTCP, TwilioTCP)
			listen = `"udp://0.0.0.0:0", "tcp://0.0.0.0:0"`
		}
	}
	return id, instanceID + fmt.Sprintf(`instance_name = %q
hostname = "linkx-%d"
ipv4 = "10.144.0.%d/24"
listeners = [%s]
stun_servers = [%s]
stun_servers_v6 = []
tcp_stun_servers = [%s]
[network_identity]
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
enable_ipv6 = %t
enable_exit_node = false
accept_dns = false
disable_upnp = true
disable_relay_data = true
relay_network_whitelist = ""
disable_kcp_input = true
disable_quic_input = true
p2p_only = true
disable_p2p = %t
disable_tcp_hole_punching = %t
disable_udp_hole_punching = %t
multi_thread = false
`, id, role, role, listen, stun, tcpStun, name, secret, peer, !local, local, local, local), nil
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

// WebRTC and EasyTier share UDP servers. TCP Binding needs two distinct
// responders. Only STUN is used, never TURN allocation or peer registration.
const (
	LinkXSTUN      = "linkx.mushayu.com:3478"
	CloudflareSTUN = "stun.cloudflare.com:3478"
	CloudflareTCP  = "turn.cloudflare.com:3478"
	TwilioTCP      = "global.turn.twilio.com:3478"
)

// Let the host recover first, so both ends do not rebuild in lockstep.
type joinWatch struct{ since, next time.Time }

func (w *joinWatch) sample(now time.Time, state string, host bool) error {
	if state != "waiting" {
		w.since = time.Time{}
		return nil
	}
	if w.since.IsZero() {
		w.since = now
	}
	timeout := 65 * time.Second
	if host {
		timeout = 35 * time.Second
	}
	if now.Sub(w.since) >= timeout {
		return ErrCoordination
	}
	return nil
}

type PacketSocket interface {
	Port() uint16
	Send([]byte, uint16) error
	Receive([]byte, uint16) (int, error)
	Close() error
}
type PacketFactory interface{ OpenPacket() (PacketSocket, error) }
