//go:build cgo && (darwin || windows)

package easytier

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// Both devices contact a third, non-forwarding node in the host process.
// The guest reaches its loopback-only listener through the pinned LinkX
// session. Only the two endpoints have P2P enabled and bind service streams.
type assistedPair struct {
	bridged atomic.Bool
	Pair
	cancel   context.CancelFunc
	seed     Pair
	listener net.Listener
	once     sync.Once
	done     chan struct{}
}

func (p *assistedPair) Close() {
	p.once.Do(func() {
		p.cancel()
		if p.listener != nil {
			p.listener.Close()
		}
		if p.Pair != nil {
			p.Pair.Close()
		}
		if p.seed != nil {
			p.seed.Close()
		}
		if p.done != nil {
			<-p.done
		}
	})
}

func (e *Engine) Start(ctx context.Context, host bool, name, secret string, exchange Exchange) (Pair, error) {
	if exchange == nil {
		return nil, ErrUnavailable
	}
	life, cancel := context.WithCancel(context.Background())
	p := &assistedPair{cancel: cancel}
	ok := false
	defer func() {
		if !ok {
			p.Close()
		}
	}()
	endpoint := *e
	var err error
	if host {
		endpoint.seedID = uuid.New()
		p.seed, err = (&Engine{coordinator: true, seedID: endpoint.seedID}).start(ctx, false, name, secret)
		if err != nil {
			return nil, err
		}
		endpoint.seedPort, err = p.seed.(*instance).seedPort(ctx)
		if err != nil {
			return nil, err
		}
	} else {
		p.listener, err = net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		endpoint.seedPort = uint16(p.listener.Addr().(*net.TCPAddr).Port)
	}
	p.Pair, err = endpoint.start(ctx, host, name, secret)
	if err != nil {
		return nil, err
	}
	// Before admitting the remote bridge the only possible coordinator
	// member is our local endpoint. Require native authentication in both
	// directions, not merely a successful socket open.
	if host {
		// Keep the loopback connector as a fallback on runtimes where the
		// process-local transport is unavailable. Never admit a partial pair.
		ringCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		joined := p.waitLocal(ringCtx)
		stop()
		if !joined {
			if ctx.Err() != nil {
				return nil, ErrLocalJoin
			}
			p.Pair.Close()
			endpoint.seedID = uuid.Nil
			p.Pair, err = endpoint.start(ctx, true, name, secret)
			if err != nil {
				return nil, err
			}
			if !p.waitLocal(ctx) {
				return nil, ErrLocalJoin
			}
		}
	}
	p.done = make(chan struct{})
	go p.rendezvous(life, exchange, endpoint.seedPort)
	ok = true
	return p, nil
}

func (p *assistedPair) rendezvous(ctx context.Context, exchange Exchange, port uint16) {
	defer close(p.done)
	for ctx.Err() == nil {
		var local, remote net.Conn
		var err error
		if p.listener != nil {
			local, err = p.listener.Accept()
			if err != nil {
				return
			}
		}
		attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
		remote, err = exchange(attempt)
		if err == nil && p.listener == nil {
			local, err = (&net.Dialer{}).DialContext(attempt, "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		}
		cancel()
		if err == nil {
			p.bridged.Store(true)
			bridge(ctx, local, remote)
			p.bridged.Store(false)
		} else {
			if local != nil {
				local.Close()
			}
			if remote != nil {
				remote.Close()
			}
		}
		if pause(ctx) != nil {
			return
		}
	}
}
func bridge(ctx context.Context, local, remote net.Conn) {
	done := make(chan struct{}, 2)
	copySide := func(dst, src net.Conn) { _, _ = io.Copy(dst, src); done <- struct{}{} }
	go copySide(local, remote)
	go copySide(remote, local)
	select {
	case <-done:
	case <-ctx.Done():
	}
	local.Close()
	remote.Close()
}

func (p *assistedPair) waitLocal(ctx context.Context) bool {
	start := time.Now()
	for ctx.Err() == nil {
		if p.seed.(*instance).peerCount() > 0 && p.Pair.(*instance).peerCount() > 0 {
			return true
		}
		if startupPause(ctx, start) != nil {
			break
		}
	}
	return false
}

// Preserve the v1 coordinator enum for older clients. Join identifies the
// missing step without exposing a socket address, instance ID or peer list.
func (p *assistedPair) coordination() (string, string) {
	ep := p.Pair.(*instance).peerCount()
	if ep < 0 {
		return "unavailable", ""
	}
	if p.seed != nil {
		n := p.seed.(*instance).peerCount()
		switch {
		case n < 0:
			return "unavailable", ""
		case ep == 0 || n == 0:
			return "waiting", "local"
		case !p.bridged.Load():
			return "waiting", "bridge"
		case n < 2:
			return "waiting", "peer"
		default:
			return "both", "ready"
		}
	}
	if !p.bridged.Load() {
		return "waiting", "bridge"
	}
	if ep == 0 {
		return "waiting", "local"
	}
	return "connected", "ready"
}

func (p *assistedPair) ConnectLane(ctx context.Context, index int) (net.Conn, error) {
	return p.Pair.(*instance).ConnectLane(ctx, index)
}

func (p *assistedPair) Startup() Startup { return p.Pair.(*instance).Startup() }

func (p *assistedPair) Diagnostics() Diagnostics {
	ep := p.Pair.(*instance)
	d := nativeNAT(ep.id)
	d.Attempts = ep.attempts.Load()
	d.Code = int(ep.lastCode.Load())
	d.Coordinator, d.Join = p.coordination()
	return d
}

// Only a stalled local rendezvous is grounds for rebuilding. Never interrupt
// a live stream, trust a peer's report, or reset a healthy pair due to NAT.
func (p *assistedPair) Connect(ctx context.Context) (net.Conn, error) {
	ep := p.Pair.(*instance)
	// A virtual TCP SYN sent via the coordinator before direct admission can
	// sit in the stack until its next retransmit. Never delay accept, existing
	// paths, later reconnects on this instance, or independent lane creation.
	if p.seed == nil && ep.attempts.Load() == 0 {
		if err := waitFirstRoute(ctx, ep.started, ep.Startup, ep.peerCount); err != nil {
			return nil, err
		}
	}
	var w joinWatch
	return ep.connect(ctx, func() error {
		now := time.Now()
		if now.Before(w.next) {
			return nil
		}
		w.next = now.Add(4 * time.Second)
		state, _ := p.coordination()
		return w.sample(now, state, p.seed != nil)
	})
}

func (p *assistedPair) OpenPacket() (PacketSocket, error) { return p.Pair.(*instance).OpenPacket() }
