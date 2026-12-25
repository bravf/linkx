//go:build cgo && (darwin || windows)

package easytier

/*
#include "shim.h"
*/
import "C"

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

func loadNative(path string) bool {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	return C.lx_load(p) == 1
}

type instance struct {
	attempts         atomic.Uint32
	lastCode         atomic.Int32
	id               string
	host             bool
	handle, listener C.U
	laneListeners    [DataLanes]C.U
	started          time.Time
	mu               sync.Mutex
	pending          map[C.U]chan int
	done             chan struct{}
	once             sync.Once
}

func remove(id string) {
	p := C.CString(id)
	defer C.free(unsafe.Pointer(p))
	C.lx_delete(p)
}
func (e *Engine) start(ctx context.Context, host bool, name, secret string) (Pair, error) {
	if !loaded {
		return nil, ErrUnavailable
	}
	id, cfg, err := e.config(host, name, secret)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	c := C.CString(cfg)
	defer C.free(unsafe.Pointer(c))
	if C.lx_start(c) != 0 {
		return nil, errors.New("直连组件启动失败")
	}
	p := C.CString(id)
	defer C.free(unsafe.Pointer(p))
	s := &instance{id: id, host: host, done: make(chan struct{}), pending: make(map[C.U]chan int)}
	begin := time.Now()
	var h C.U
	for C.lx_open(p, &h) != 0 {
		if err := startupPause(ctx, begin); err != nil {
			remove(id)
			return nil, err
		}
	}
	s.started = time.Now()
	s.handle = h
	go s.pump()
	if host {
		for {
			s.listener, err = s.call(2, 0, nil)
			if err == nil {
				break
			}
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) || startupPause(ctx, begin) != nil {
				s.Close()
				return nil, err
			}
		}
	}
	return s, nil
}
func (s *instance) Close() {
	s.once.Do(func() {
		C.lx_stop(s.handle)
		<-s.done
		remove(s.id)
	})
}
func (s *instance) pump() {
	defer close(s.done)
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, ch := range s.pending {
			ch <- 4
		}
		s.pending = nil
	}()
	var batch [16]C.Done
	for {
		n := C.lx_wait(s.handle, &batch[0], 16)
		if n < 0 {
			return
		}
		s.mu.Lock()
		for _, d := range batch[:int(n)] {
			if ch := s.pending[d.id]; ch != nil {
				delete(s.pending, d.id)
				ch <- int(d.status)
			} else {
				C.lx_free(s.handle, d.id)
			}
		}
		s.mu.Unlock()
	}
}
func status(code int) error {
	if code < 0 {
		code = -code
	}
	switch code {
	case 0:
		return nil
	case 2:
		return os.ErrDeadlineExceeded
	case 1, 3, 4:
		return net.ErrClosed
	}
	return nativeError(code)
}

// Register the operation before the shared completion pump can dispatch it.
// No Go pointer is retained by the library after submission.
func (s *instance) call(kind int, r C.U, b []byte) (C.U, error) {
	return s.submit(kind, r, b, port)
}
func (s *instance) submit(kind int, r C.U, b []byte, dst uint16) (C.U, error) {
	var addr C.Addr
	return s.packetCall(kind, r, b, dst, &addr)
}
func (s *instance) packetCall(kind int, r C.U, b []byte, dst uint16, addr *C.Addr) (C.U, error) {
	var op, out C.U
	var peer C.Addr
	peer.family = 4
	peer.port = C.uint16_t(dst)
	peer.address[0] = 10
	peer.address[1] = 144
	peer.address[3] = 1
	if kind == 7 && s.host {
		peer.address[3] = 2
	}
	var ptr *C.uint8_t
	if len(b) > 0 {
		ptr = (*C.uint8_t)(unsafe.Pointer(&b[0]))
	}
	ch := make(chan int, 1)
	s.mu.Lock()
	if s.pending == nil {
		s.mu.Unlock()
		return 0, net.ErrClosed
	}
	rc := C.lx_submit(s.handle, C.int(kind), r, peer, ptr, C.N(len(b)), &op)
	if rc == 0 {
		s.pending[op] = ch
	}
	s.mu.Unlock()
	// The instance handle is published before the asynchronous stack is
	// running. ABI v3 reports InstanceStopped for this short startup window.
	if rc == -3 && (kind == 1 || kind == 2) && time.Since(s.started) < 10*time.Second {
		return 0, ErrUnavailable
	}
	if rc != 0 {
		return 0, status(int(rc))
	}
	if err := status(<-ch); err != nil {
		C.lx_free(s.handle, op)
		return 0, err
	}
	rc = C.lx_take(s.handle, C.int(kind), op, ptr, C.N(len(b)), &out, addr)
	if rc != 0 {
		C.lx_free(s.handle, op)
		return 0, status(int(rc))
	}
	return out, nil
}
func (s *instance) Connect(ctx context.Context) (net.Conn, error) {
	return s.connect(ctx, nil)
}
func (s *instance) connect(ctx context.Context, check func() error) (net.Conn, error) {
	kind := 1
	if s.host {
		kind = 3
	}
	for ctx.Err() == nil {
		if check != nil {
			if err := check(); err != nil {
				return nil, err
			}
		}
		s.attempts.Add(1)
		r, err := s.call(kind, s.listener, nil)
		if err == nil {
			s.lastCode.Store(0)
			return &stream{s: s, r: r}, nil
		}
		if errors.Is(err, net.ErrClosed) {
			return nil, err
		}
		code := nativeError(12)
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			code = 2
		case errors.Is(err, ErrUnavailable):
			code = 3
		default:
			errors.As(err, &code)
		}
		s.lastCode.Store(int32(code))
		// A changed network or invalid handle cannot be repaired by retrying
		// on the same instance. Recreate only EasyTier, keeping LinkX online.
		switch code {
		case 7, 8, 10, 11, 13:
			return nil, err
		}
		if code == 5 && time.Since(s.started) > 5*time.Second {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
		} else if pause(ctx) != nil {
			break
		}
	}
	return nil, ctx.Err()
}

// Each index has one worker for the lifetime of the pair. Keep its
// listener across retries. Closing the instance frees all listeners.
func (s *instance) ConnectLane(ctx context.Context, index int) (net.Conn, error) {
	if index < 0 || index >= DataLanes {
		return nil, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dst := uint16(port + 1 + index)
	kind := 1
	var listener C.U
	if s.host {
		kind = 3
		listener = s.laneListeners[index]
		if listener == 0 {
			var err error
			listener, err = s.submit(2, 0, nil, dst)
			if err != nil {
				return nil, err
			}
			s.laneListeners[index] = listener
		}
	}
	r, err := s.submit(kind, listener, nil, dst)
	if err != nil {
		return nil, err
	}
	c := &stream{s: s, r: r, lanePort: dst}
	if err := ctx.Err(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

type stream struct {
	lanePort uint16
	s        *instance
	r        C.U
	once     sync.Once
}

func (c *stream) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	n, e := c.s.call(4, c.r, b[:min(len(b), 65536)])
	if n == 0 && e == nil {
		e = io.EOF
	}
	return int(n), e
}
func (c *stream) Write(b []byte) (int, error) {
	total := 0
	for len(b) > 0 {
		n, e := c.s.call(5, c.r, b[:min(len(b), 65536)])
		if e != nil {
			return total, e
		}
		if n == 0 || int(n) > len(b) {
			return total, io.ErrShortWrite
		}
		total += int(n)
		b = b[n:]
	}
	return total, nil
}
func (c *stream) Close() error { c.once.Do(func() { C.lx_close(c.s.handle, c.r) }); return nil }
func (c *stream) addr(host bool) net.Addr {
	if host {
		p := int(c.lanePort)
		if p == 0 {
			p = port
		}
		return &net.TCPAddr{IP: net.IPv4(10, 144, 0, 1), Port: p}
	}
	return &net.TCPAddr{IP: net.IPv4(10, 144, 0, 2)}
}
func (c *stream) LocalAddr() net.Addr  { return c.addr(c.s.host) }
func (c *stream) RemoteAddr() net.Addr { return c.addr(!c.s.host) }
func (c *stream) deadline(dir int, t time.Time) error {
	ms := ^uint64(0)
	if !t.IsZero() {
		ms = uint64(max(0, time.Until(t).Milliseconds()))
	}
	return status(int(C.lx_deadline(c.s.handle, c.r, C.N(dir), C.U(ms))))
}
func (c *stream) SetDeadline(t time.Time) error      { return c.deadline(3, t) }
func (c *stream) SetReadDeadline(t time.Time) error  { return c.deadline(1, t) }
func (c *stream) SetWriteDeadline(t time.Time) error { return c.deadline(2, t) }

func (s *instance) seedPort(ctx context.Context) (uint16, error) {
	p := C.CString(s.id)
	defer C.free(unsafe.Pointer(p))
	for {
		n := C.lx_seed_port(p)
		if n > 0 && n <= 65535 {
			return uint16(n), nil
		}
		if err := startupPause(ctx, s.started); err != nil {
			return 0, err
		}
	}
}
func (s *instance) Startup() Startup {
	p := C.CString(s.id)
	defer C.free(unsafe.Pointer(p))
	var v [7]C.U
	if C.lx_startup(p, &v[0]) != 0 {
		return Startup{}
	}
	d := Startup{uint64(v[0]), uint64(v[1]), uint64(v[2]), uint64(v[3]), uint64(v[4]), uint64(v[5]), uint64(v[6])}
	if !d.Valid() {
		return Startup{}
	}
	return d
}

func (s *instance) peerCount() int {
	p := C.CString(s.id)
	defer C.free(unsafe.Pointer(p))
	return int(C.lx_peer_count(p))
}

// EasyTier returns all instances at once. Share one short-lived, reduced
// snapshot across peers. Never hold the LinkX manager lock across this FFI.
var natCache struct {
	sync.Mutex
	at     time.Time
	values map[string]Diagnostics
}

func nativeNAT(id string) Diagnostics {
	natCache.Lock()
	defer natCache.Unlock()
	if time.Since(natCache.at) < 3*time.Second {
		return natCache.values[id]
	}
	// At most 32 links with one endpoint and one coordinator each.
	var infos [64]C.LXInfo
	n := int(C.lx_infos(&infos[0], C.size_t(len(infos))))
	defer C.lx_release_infos(&infos[0], C.size_t(len(infos)))
	values := make(map[string]Diagnostics)
	if n > 0 && n <= len(infos) {
		for _, it := range infos[:n] {
			if it.key == nil || it.value == nil {
				continue
			}
			name := C.GoString(it.key)
			if len(name) != 37 || name[35:] == "-3" {
				continue
			}
			values[name] = parseNAT([]byte(C.GoString(it.value)))
		}
	}
	natCache.at = time.Now()
	natCache.values = values
	return values[id]
}

// Per-flow sockets are scoped to a single private, encrypted device pair.
// Neither the virtual address nor a host port is supplied by the caller.
type packetSocket struct {
	*stream
	port uint16
}

func (s *instance) OpenPacket() (PacketSocket, error) {
	var addr C.Addr
	r, err := s.packetCall(6, 0, nil, 0, &addr)
	if err != nil {
		return nil, err
	}
	return &packetSocket{&stream{s: s, r: r}, uint16(addr.port)}, nil
}
func (p *packetSocket) Port() uint16 { return p.port }
func (p *packetSocket) Send(b []byte, port uint16) error {
	if port == 0 || len(b) > 65507 {
		return ErrUnavailable
	}
	n, e := p.s.submit(7, p.r, b, port)
	if e == nil && int(n) != len(b) {
		return io.ErrShortWrite
	}
	return e
}
func (p *packetSocket) Receive(b []byte, port uint16) (int, error) {
	want := C.uint8_t(1)
	if p.s.host {
		want = 2
	}
	for {
		var a C.Addr
		n, e := p.s.packetCall(8, p.r, b, 0, &a)
		if e != nil {
			return 0, e
		}
		if a.family == 4 && a.address[0] == 10 && a.address[1] == 144 && a.address[2] == 0 && a.address[3] == want && uint16(a.port) == port {
			return int(n), nil
		}
	}
}
