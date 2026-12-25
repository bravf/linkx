//go:build linkx_et_test && cgo && (darwin || windows)

package transportlab

import (
	"context"
	"errors"
	"time"

	"linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/servicequic"
)

// Use the same authenticated setup and the exact stream adapter as the app.
// A fallback is a failed QUIC test, even if the TCP path still works.
func quicPair(parent context.Context, sides [2]*side) (*servicequic.Session, func(), error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	type answer struct {
		host bool
		s    *servicequic.Session
		err  error
	}
	done := make(chan answer, 2)
	left, right := make(chan uint16, 2), make(chan uint16, 2)
	for _, side := range sides {
		go func() {
			in, out := left, right
			if side.host {
				in, out = out, in
			}
			s, err := servicequic.Establish(ctx, side.host, side.pair.(easytier.PacketFactory), side.cfg, 96, func(v uint16) (uint16, error) {
				out <- v
				select {
				case r := <-in:
					return r, nil
				case <-ctx.Done():
					return 0, ctx.Err()
				}
			})
			if err == nil && s == nil {
				err = errors.New("unexpected TCP fallback")
			}
			done <- answer{side.host, s, err}
		}()
	}
	a, b := <-done, <-done
	if !a.host {
		a, b = b, a
	}
	close := func() {
		if b.s != nil {
			b.s.Close()
		}
		if a.s != nil {
			a.s.Close()
		}
	}
	if err := errors.Join(a.err, b.err); err != nil {
		close()
		return nil, nil, err
	}
	go func() {
		for {
			c, e := a.s.Accept()
			if e != nil {
				return
			}
			go serveHTTP(c)
		}
	}()
	return b.s, close, nil
}
