//go:build linkx_et_test

package easytier

// Only compiled into the isolated integration test. It cannot use a public
// node, STUN server, peer address or production pairing store.
import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"sync"
)

type LoopbackFactory struct {
	mu    sync.Mutex
	ports map[string]uint16
}

func Loopback(path, digest string) *LoopbackFactory {
	if !load(path, digest) {
		return nil
	}
	return &LoopbackFactory{ports: map[string]uint16{}}
}
func (f *LoopbackFactory) Start(ctx context.Context, host bool, name, secret string, exchange Exchange) (Pair, error) {

	f.mu.Lock()
	port := f.ports[name]
	if port == 0 {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			f.mu.Unlock()
			return nil, err
		}
		port = uint16(ln.Addr().(*net.TCPAddr).Port)
		ln.Close()
		f.ports[name] = port
	}
	f.mu.Unlock()
	return (&Engine{local: true, listen: port}).Start(ctx, host, name, secret, exchange)
}

// RoutedFixture allows the same desktop test to force a native relay or
// supply a separate loopback P2P candidate, without public discovery.
type RoutedFixture struct {
	*LoopbackFactory
	Direct bool
}

func (f *RoutedFixture) Start(ctx context.Context, host bool, name, secret string, exchange Exchange) (Pair, error) {
	if !f.Direct {
		return (&Engine{local: true}).Start(ctx, host, name, secret, exchange)
	}
	return f.LoopbackFactory.Start(ctx, host, name, secret, exchange)
}

// Independent test-only native listener. It never receives a visitor key.
func FixtureSeed(ctx context.Context, name string) (string, func(), error) {
	token := func() string { var b [24]byte; rand.Read(b[:]); return base64.RawURLEncoding.EncodeToString(b[:]) }
	inst, e := (&Engine{coordinator: true, foreign: name}).start(ctx, false, token(), token())
	if e != nil {
		return "", nil, e
	}
	port, e := inst.(*instance).seedPort(ctx)
	if e != nil {
		inst.Close()
		return "", nil, e
	}
	return fmt.Sprintf("127.0.0.1:%d", port), inst.Close, nil
}

func Local(udp bool, ctx context.Context, path, digest, name, key string, host bool, p uint16) (Pair, error) {
	if !load(path, digest) {
		return nil, ErrUnavailable
	}
	return (&Engine{local: true, fixtureUDP: udp, listen: p}).start(ctx, host, name, key)
}
func Seed(ctx context.Context, path, digest, name, key string) (Pair, uint16, error) {
	if !load(path, digest) {
		return nil, 0, ErrUnavailable
	}
	s, err := (&Engine{coordinator: true}).start(ctx, false, name, key)
	if err != nil {
		return nil, 0, err
	}
	port, err := s.(*instance).seedPort(ctx)
	if err != nil {
		s.Close()
		return nil, 0, err
	}
	return s, port, nil
}
func Leaf(ctx context.Context, host bool, name, key string, seed, direct uint16) (Pair, error) {
	return (&Engine{local: true, seedPort: seed, listen: direct}).start(ctx, host, name, key)
}
func Route(p Pair) string { return (&assistedPair{Pair: p}).TargetPath() }
