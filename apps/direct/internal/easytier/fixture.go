//go:build linkx_et_test

package easytier

// Only compiled into the isolated integration test. It cannot use a public
// node, STUN server, peer address or production pairing store.
import (
	"context"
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
