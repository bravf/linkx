// Package servicequic multiplexes service streams inside a single, directional
// EasyTier network. The only packet destination is the other member of the pair.
package servicequic

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"linkx.local/direct/internal/easytier"
)

const protocol = "linkx-quic-service-v1"

type socket interface {
	easytier.PacketSocket
	SetDeadline(time.Time) error
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}
type wire struct {
	socket
	local, remote *net.UDPAddr
}

func (w *wire) LocalAddr() net.Addr { return w.local }
func (w *wire) ReadFrom(b []byte) (int, net.Addr, error) {
	n, err := w.Receive(b, uint16(w.remote.Port))
	return n, w.remote, err
}
func (w *wire) WriteTo(b []byte, addr net.Addr) (int, error) {
	a, ok := addr.(*net.UDPAddr)
	if !ok || a == nil || a.Port != w.remote.Port || !a.IP.Equal(w.remote.IP) {
		return 0, net.ErrClosed
	}
	// The first flight can precede EasyTier route convergence. A missing
	// route is a lost datagram. Let QUIC retransmit within its handshake budget.
	if err := w.Send(b, uint16(w.remote.Port)); err != nil && !easytier.RoutePending(err) {
		return 0, err
	}
	return len(b), nil
}

type Session struct {
	conn    *quic.Conn
	tr      *quic.Transport
	once    sync.Once
	streams atomic.Int32
}

// Exchange is ordered and bound to an authenticated directional network.
// The first value is a port, the second the result of the pinned handshake.
type Exchange func(uint16) (uint16, error)

// Establish runs before any application stream is opened. Only a bilateral
// decision to use the authenticated TCP carrier returns (nil,nil). Interrupted
// negotiation aborts this attempt. No business data is ever replayed.
func Establish(ctx context.Context, host bool, factory easytier.PacketFactory, cfg *tls.Config, limit int, exchange Exchange) (*Session, error) {
	var sock socket
	var port uint16
	if factory != nil {
		p, err := factory.OpenPacket()
		for err == easytier.ErrStarting && ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(40 * time.Millisecond):
			}
			p, err = factory.OpenPacket()
		}
		if err == nil {
			var valid bool
			sock, valid = p.(socket)
			if valid {
				port = sock.Port()
			} else {
				p.Close()
			}
		}
	}
	peer, err := exchange(port)
	if err != nil || port == 0 || peer == 0 {
		if sock != nil {
			sock.Close()
		}
		return nil, err
	}
	endpoint := func(role byte, port uint16) *net.UDPAddr {
		return &net.UDPAddr{IP: net.IPv4(10, 144, 0, role), Port: int(port)}
	}
	role := byte(2)
	if host {
		role = 1
	}
	w := &wire{sock, endpoint(role, port), endpoint(3-role, peer)}
	s := &Session{tr: &quic.Transport{Conn: w}}
	trial, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tlsCfg := cfg.Clone()
	tlsCfg.NextProtos = []string{protocol}
	qcfg := &quic.Config{
		InitialPacketSize: 1200, DisablePathMTUDiscovery: true,
		HandshakeIdleTimeout: 8 * time.Second, MaxIdleTimeout: 18 * time.Second, KeepAlivePeriod: 3 * time.Second,
		MaxIncomingStreams: int64(limit), MaxIncomingUniStreams: -1,
	}
	if host {
		var ln *quic.Listener
		ln, err = s.tr.Listen(tlsCfg, qcfg)
		if err == nil {
			s.conn, err = ln.Accept(trial)
			ln.Close()
		}
	} else {
		qcfg.MaxIncomingStreams = -1
		s.conn, err = s.tr.Dial(trial, w.remote, tlsCfg, qcfg)
	}
	var vote uint16
	if err == nil && s.conn != nil && s.conn.Context().Err() == nil {
		vote = 1
	}
	remote, err := exchange(vote)
	if err != nil || remote > 1 || ctx.Err() != nil {
		s.Close()
		if err == nil {
			err = net.ErrClosed
		}
		return nil, err
	}
	if vote == 0 || remote == 0 {
		s.Close()
		return nil, nil
	}
	return s, nil
}
func (s *Session) Close() error {
	s.once.Do(func() {
		if s.conn != nil {
			s.conn.CloseWithError(0, "")
		}
		// The virtual socket is caller-owned. Close it first to wake a blocked
		// native read even on backends that only apply deadlines to future calls.
		s.tr.Conn.Close()
		s.tr.Close()
	})
	return nil
}
func (s *Session) CloseChan() <-chan struct{} { return s.conn.Context().Done() }
func (s *Session) IsClosed() bool             { return s.conn.Context().Err() != nil }
func (s *Session) NumStreams() int            { return int(s.streams.Load()) }

// The QUIC stack handles keepalive and idle expiry. This is a transport
// measurement, not proof of a healthy target service.
func (s *Session) RTT() time.Duration { return s.conn.ConnectionStats().SmoothedRTT }
func (s *Session) Accept() (net.Conn, error) {
	st, e := s.conn.AcceptStream(s.conn.Context())
	return s.wrap(st, e)
}
func (s *Session) OpenContext(ctx context.Context) (net.Conn, error) {
	st, e := s.conn.OpenStreamSync(ctx)
	return s.wrap(st, e)
}
func (s *Session) wrap(st *quic.Stream, e error) (net.Conn, error) {
	if e != nil {
		return nil, e
	}
	s.streams.Add(1)
	return &stream{Stream: st, session: s}, nil
}

type stream struct {
	*quic.Stream
	session *Session
	once    sync.Once
	writer  sync.Mutex
	closed  atomic.Bool
}

func (c *stream) LocalAddr() net.Addr  { return c.session.conn.LocalAddr() }
func (c *stream) RemoteAddr() net.Addr { return c.session.conn.RemoteAddr() }
func (c *stream) Write(p []byte) (int, error) {
	c.writer.Lock()
	defer c.writer.Unlock()
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	return c.Stream.Write(p)
}
func (c *stream) Close() error {
	c.once.Do(func() {
		c.closed.Store(true)
		c.CancelRead(0)
		if !c.writer.TryLock() {
			// A write blocked on flow control cannot be joined by sending FIN.
			c.CancelWrite(1)
			c.writer.Lock()
		} else {
			c.Stream.Close()
		}
		c.writer.Unlock()
		c.session.streams.Add(-1)
	})
	return nil
}
