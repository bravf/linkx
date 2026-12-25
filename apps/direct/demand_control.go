package main

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"linkx.local/cloud/fabric"
)

// One authenticated WebSocket per device. Each peer gets a private TLS
// stream. Only unacknowledged TLS records are retained across reconnects.
// No business streams or native tunnel bytes can enter the device bus.
type deviceBus struct {
	connected atomic.Bool
	cancel    context.CancelFunc
	out       chan fabric.Frame
}

func (m *manager) credentials() (fabric.Identity, error) {
	card, k, e := m.identity()
	if e != nil || card.Number == "" {
		return fabric.Identity{}, invalidCode
	}
	return fabric.Identity{ID: card.ID, Number: card.Number, Key: k}, nil
}
func (m *manager) ensureBus() {
	if m.bus != nil || (m.loopback && m.api == discoveryAPIBase) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &deviceBus{cancel: cancel, out: make(chan fabric.Frame, 512)}
	m.bus = b
	go func() {
		retry := time.Second
		for ctx.Err() == nil {
			id, e := m.credentials()
			if e == nil {
				c, err := fabric.Dial(ctx, m.api, fabric.Control, id, "", "")
				if err == nil {
					b.serve(ctx, m, c)
					retry = time.Second
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(jitter(retry)):
				retry = min(15*time.Second, 2*retry)
			}
		}
	}()
}
func (b *deviceBus) serve(parent context.Context, m *manager, c *websocket.Conn) {
	ctx, cancel := context.WithCancel(parent)
	b.connected.Store(true)
	defer b.connected.Store(false)
	defer c.CloseNow()
	defer cancel()
	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case f := <-b.out:
				if fabric.Write(ctx, c, f) != nil {
					return
				}
			}
		}
	}()
	m.mu.Lock()
	for _, l := range m.links {
		select {
		case l.resume <- struct{}{}:
		default:
		}
	}
	m.mu.Unlock()
	for {
		f, e := fabric.Read(ctx, c)
		if e != nil {
			return
		}
		m.mu.Lock()
		if l := m.links[f.Peer]; l != nil {
			select {
			case l.frames <- f:
			default:
				l.cancel()
			}
		}
		m.mu.Unlock()
	}
}
func (l *link) proof(sender, receiver string, f fabric.Frame) string {
	data, _ := json.Marshal([]string{"LinkX/5/certificate", sender, receiver, f.Epoch, f.Cert})
	return mac(l.secret, data)
}
func (l *link) connect() error {
	if l.m.engine == nil {
		return errors.New("网络组件未加载，请重新安装")
	}
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return e
	}
	local, e := issuePeerCertificate(key, time.Now())
	if e != nil {
		return e
	}
	epoch, e := randomID()
	if e != nil {
		return e
	}
	l.m.mu.Lock()
	self, b := l.m.cfg.Self.ID, l.m.bus
	l.m.mu.Unlock()
	if b == nil {
		return errOfferPending
	}
	hello := fabric.Frame{Peer: l.peerID, Epoch: epoch, Cert: base64.RawURLEncoding.EncodeToString(local.Certificate[0])}
	hello.Proof = l.proof(self, l.peerID, hello)
	defer func() {
		select {
		case b.out <- fabric.Frame{Peer: l.peerID, Epoch: epoch, Forget: true}:
		default:
		}
	}()
	raw, wire := net.Pipe()
	defer raw.Close()
	defer wire.Close()
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	results := make(chan error, 1)
	chunks := make(chan []byte)
	go func() {
		for {
			buf := make([]byte, 24<<10)
			n, err := wire.Read(buf)
			if err != nil {
				return
			}
			select {
			case chunks <- buf[:n]:
			case <-ctx.Done():
				return
			}
		}
	}()
	var sent, recv uint64
	var unacked []fabric.Frame
	var remote string
	emit := func(f fabric.Frame) error {
		// Offline records stay in this peer's bounded TLS replay window.
		// Filling the shared writer while offline would cancel unrelated peers.
		if !b.connected.Load() {
			return nil
		}
		f.Ack = recv
		select {
		case b.out <- f:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		default:
			return errControlLost
		}
	}
	announce := func() error { hello.To = remote; return emit(hello) }
	if e = announce(); e != nil {
		return e
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e := <-results:
			return e
		case <-l.resume:
			if announce() != nil {
				return errControlLost
			}
		case now := <-tick.C:
			if remote == "" {
				if now.Sub(last) > 5*time.Second {
					l.m.mu.Lock()
					if !l.online && l.status == "connecting" {
						l.status = "offline"
					}
					l.m.mu.Unlock()
				}
				continue
			}
			if now.Sub(last) >= 10*time.Second || len(unacked) > 0 {
				if announce() != nil {
					return errControlLost
				}
			}
		case data := <-chunks:
			if len(unacked) >= 48 || remote == "" {
				return errControlLost
			}
			sent++
			f := fabric.Frame{Peer: l.peerID, Epoch: epoch, To: remote, Seq: sent, Body: data}
			unacked = append(unacked, f)
			if emit(f) != nil {
				return errControlLost
			}
		case f := <-l.frames:
			if f.To != "" && f.To != epoch {
				continue
			}
			if f.Cert != "" {
				if !hmac.Equal([]byte(f.Proof), []byte(l.proof(l.peerID, self, f))) {
					continue
				}
				if remote != "" && remote != f.Epoch {
					return errControlLost
				}
				if remote == "" {
					cert := parsePeerCertificate(f.Cert)
					if cert == nil {
						return invalidCode
					}
					remote = f.Epoch
					if announce() != nil {
						return errControlLost
					}
					go func() {
						cfg := peerTLS(local, cert)
						cfg.NextProtos = []string{"linkx-control-v5"}
						var secure *tls.Conn
						if l.host {
							secure = tls.Server(raw, cfg)
						} else {
							secure = tls.Client(raw, cfg)
						}
						hs, end := context.WithTimeout(ctx, 15*time.Second)
						err := secure.HandshakeContext(hs)
						end()
						if err != nil || secure.ConnectionState().NegotiatedProtocol != "linkx-control-v5" {
							results <- errControlLost
							return
						}
						l.m.mu.Lock()
						l.sessionKeys = newSessionKeys(l.m.engine, secure.ConnectionState(), local, cert)
						l.perf.signaling.record(l.started)
						ok := l.sessionKeys != nil
						l.m.mu.Unlock()
						if !ok {
							results <- invalidCode
							return
						}
						results <- l.control(framed{secure})
					}()
				} else if f.To == "" {
					if announce() != nil {
						return errControlLost
					}
				}
			}
			if remote == "" || f.Epoch != remote || f.To != epoch {
				continue
			}
			last = time.Now()
			if f.Ack > sent {
				return invalidCode
			}
			for len(unacked) > 0 && unacked[0].Seq <= f.Ack {
				unacked[0] = fabric.Frame{}
				unacked = unacked[1:]
			}
			if f.Cert != "" {
				for _, pending := range unacked {
					if emit(pending) != nil {
						return errControlLost
					}
				}
				continue
			}
			if f.Seq == 0 {
				continue
			}
			if f.Seq == recv+1 {
				wire.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := wire.Write(f.Body); err != nil {
					return io.ErrClosedPipe
				}
				recv++
			}
			if emit(fabric.Frame{Peer: l.peerID, Epoch: epoch, To: remote}) != nil {
				return errControlLost
			}
		}
	}
}
