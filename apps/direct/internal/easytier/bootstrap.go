//go:build cgo && (darwin || windows)

package easytier

import (
	"context"
	"io"
	"net"
	"sync"
)

// Both endpoints attach to the independent cloud node. The local adapter
// only wraps a native TCP connector in the authenticated gateway transport.
type assistedPair struct {
	Pair
	cancel   context.CancelFunc
	listener net.Listener
	once     sync.Once
	done     chan struct{}
}

func (p *assistedPair) Close() {
	p.once.Do(func() { p.cancel(); p.listener.Close(); p.Pair.Close(); <-p.done })
}
func (e *Engine) Start(ctx context.Context, host bool, name, secret string, exchange Exchange) (Pair, error) {
	if exchange == nil {
		return nil, ErrUnavailable
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	next := *e
	next.seedPort = uint16(ln.Addr().(*net.TCPAddr).Port)

	endpoint, err := next.start(ctx, host, name, secret)
	if err != nil {
		ln.Close()
		return nil, err
	}
	life, cancel := context.WithCancel(context.Background())
	p := &assistedPair{Pair: endpoint, listener: ln, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		for life.Err() == nil {
			local, e := ln.Accept()
			if e != nil {
				return
			}
			remote, e := exchange(life)
			if e != nil {
				local.Close()
				if pause(life) != nil {
					return
				}
				continue
			}
			bridge(life, local, remote)
		}
	}()
	return p, nil
}
func (p *assistedPair) Diagnostics() Diagnostics {
	ep := p.Pair.(*instance)
	d := nativeNAT(ep.id)
	d.Attempts = ep.attempts.Load()
	d.Code = int(ep.lastCode.Load())
	d.Coordinator, d.Join = "waiting", "local"
	if ep.peerCount() > 0 {
		d.Coordinator, d.Join = "connected", "ready"
	}
	return d
}
func bridge(ctx context.Context, local, remote net.Conn) {
	var wg sync.WaitGroup
	closeBoth := sync.OnceFunc(func() { local.Close(); remote.Close() })
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	cp := func(dst, src net.Conn) { defer closeBoth(); _, _ = io.Copy(dst, src) }
	wg.Go(func() { cp(local, remote) })
	cp(remote, local)
	wg.Wait()
}
func (p *assistedPair) OpenPacket() (PacketSocket, error) { return p.Pair.(*instance).OpenPacket() }

// Only the target route may identify a path. Never infer it from peer count.
func (p *assistedPair) TargetPath() string {
	id := p.Pair.(*instance).id
	nativeNAT(id)
	natCache.Lock()
	defer natCache.Unlock()
	return natCache.paths[id]
}

func (p *assistedPair) Events() Events   { return p.Pair.(*instance).Events() }
func (p *assistedPair) Startup() Startup { return p.Pair.(*instance).Startup() }
