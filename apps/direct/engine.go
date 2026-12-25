package main

import (
	"context"
	"errors"
	"io"
	"linkx.local/direct/internal/drain"
	"net"

	"sync"
	"sync/atomic"
	"time"
)

type channel interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

var framePool = sync.Pool{New: func() any { return new([16384]byte) }}
var wirePool = sync.Pool{New: func() any { return new([16386]byte) }}

// Preserve a clean half-close. A hard failure in either direction must also
// unblock its sibling, even when the transport is still answering pings.
func bridge(ctx context.Context, raw channel, c net.Conn, tx, rx *atomic.Int64) {
	bridgeReady(ctx, raw, c, tx, rx, nil)
}
func bridgeReady(ctx context.Context, raw channel, c net.Conn, tx, rx *atomic.Int64, ready func() bool) {
	closeBoth := sync.OnceFunc(func() { c.Close(); raw.Close() })
	stop := context.AfterFunc(ctx, closeBoth)
	var progress drain.Progress
	done := make(chan struct{})
	finished := make(chan struct{})
	defer func() { close(finished); stop(); closeBoth(); <-done }()
	go func() {
		defer close(done)
		frame := framePool.Get().(*[16384]byte)
		defer framePool.Put(frame)
		buf := frame[:]
		buf[0] = 1
		for {
			n, e := c.Read(buf[1:])
			if ctx.Err() != nil {
				return
			}
			if n > 0 {
				raw.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if nw, err := raw.Write(buf[:n+1]); err != nil || nw != n+1 {
					closeBoth()
					return
				}
				tx.Add(int64(n))
				progress.Add(n)
			}
			if e != nil {
				if !errors.Is(e, io.EOF) {
					closeBoth()
					return
				}
				raw.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if n, err := raw.Write([]byte{0}); err != nil || n != 1 {
					closeBoth()
				} else {
					go func() { progress.Wait(ctx, finished, drain.Idle); closeBoth() }()
				}
				return
			}
		}
	}()
	// The authenticated stream carries the label first. The remote cannot
	// forward buffered bytes until grant validation and target dial succeed.
	if ready != nil && !ready() {
		return
	}
	frame := framePool.Get().(*[16384]byte)
	defer framePool.Put(frame)
	buf := frame[:]
	for {
		n, e := raw.Read(buf)
		if e != nil || n < 1 || ctx.Err() != nil {
			return
		}
		if n == 1 && buf[0] == 0 {
			if tcp, ok := c.(interface{ CloseWrite() error }); ok {
				if tcp.CloseWrite() != nil {
					return
				}
			} else {
				c.Close()
			}
			progress.Wait(ctx, done, drain.Idle)
			return
		}
		if buf[0] != 1 || n < 2 {
			return
		}
		c.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if nw, err := c.Write(buf[1:n]); err != nil || nw != n-1 {
			return
		}
		rx.Add(int64(n - 1))
		progress.Add(n - 1)
	}
}
