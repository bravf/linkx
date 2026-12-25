package fabric

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	d "linkx.local/cloud/directory"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Each native listener sees exactly one opaque visitor network. EasyTier owns
// discovery, route changes and forwarding. Only the endpoints know its key.
func NativeCore(binary string) Factory {
	return func(parent context.Context, room string) (string, func(), error) {
		if !filepath.IsAbs(binary) || d.Decode(room, 24) == nil {
			return "", nil, denied
		}
		ln, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			return "", nil, e
		}
		defer ln.Close()
		addr := ln.Addr().String()
		// The upstream CLI only tries 15888..15899 when given port zero.
		// Reserve a different ephemeral loopback port for each private process.
		rpc, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			return "", nil, e
		}
		defer rpc.Close()
		rpcAddr := rpc.Addr().String()
		dir, e := os.MkdirTemp("", "lx-seed-")
		if e != nil {
			return "", nil, e
		}
		ctx, cancel := context.WithCancel(parent)
		var secret [32]byte
		rand.Read(secret[:])
		cfg := fmt.Sprintf(`instance_name = "seed"
hostname = "seed"
listeners = ["tcp://%s"]
stun_servers = []
stun_servers_v6 = []
tcp_stun_servers = []
[network_identity]
network_name = "bootstrap"
network_secret = "%s"
[secure_mode]
enabled = true
[flags]
no_tun = true
use_smoltcp = true
private_mode = false
disable_relay_data = false
relay_network_whitelist = "lx-%s"
enable_exit_node = false
accept_dns = false
disable_kcp_input = true
disable_quic_input = true
enable_ipv6 = false
disable_upnp = true
disable_p2p = true
disable_tcp_hole_punching = true
disable_udp_hole_punching = true
multi_thread = false
`, addr, d.Encode(secret[:]), room)
		path := filepath.Join(dir, "config.toml")
		defer os.Remove(path)
		if e = os.WriteFile(path, []byte(cfg), 0600); e != nil {
			cancel()
			os.RemoveAll(dir)
			return "", nil, e
		}
		cmd := exec.CommandContext(ctx, binary, "-c", path, "--rpc-portal", rpcAddr, "--rpc-portal-whitelist", "::1/128")
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "RUST_LOG=error", "TOKIO_WORKER_THREADS=1"}
		ln.Close()
		rpc.Close()
		if e = cmd.Start(); e != nil {
			cancel()
			os.RemoveAll(dir)
			return "", nil, e
		}
		exited := make(chan struct{})
		go func() { cmd.Wait(); close(exited) }()
		stop := sync.OnceFunc(func() { cancel(); <-exited; os.RemoveAll(dir) })
		until := time.NewTimer(5 * time.Second)
		defer until.Stop()
		for {
			select {
			case <-exited:
				stop()
				return "", nil, errors.New("native bootstrap exited")
			case <-until.C:
				stop()
				return "", nil, errors.New("native bootstrap startup timeout")
			case <-time.After(35 * time.Millisecond):
				c, e := net.DialTimeout("tcp4", addr, 80*time.Millisecond)
				if e == nil {
					c.Close()
					return addr, stop, nil
				}
			}
		}
	}
}
