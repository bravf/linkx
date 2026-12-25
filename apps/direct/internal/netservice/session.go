// Package netservice accepts only one local, authenticated adapter session.
// The OS service never receives a command, executable, path or account secret.
package netservice

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"linkx.local/direct/internal/netipc"
	"net"
	"sync"
	"time"
)

var ErrUnavailable = errors.New("network service unavailable")
var ErrBusy = errors.New("network service busy")

func Request(c net.Conn, args []string) error {
	defer c.Close()
	if _, err := netipc.Parse(args); err != nil {
		return err
	}
	b, err := json.Marshal(args)
	if err != nil || len(b) > 4096 {
		return ErrUnavailable
	}
	c.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err = c.Write(binary.BigEndian.AppendUint16(nil, uint16(len(b)))); err != nil {
		return err
	}
	if _, err = c.Write(b); err != nil {
		return err
	}
	var reply [1]byte
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		return err
	}
	if reply[0] == 2 {
		return ErrBusy
	}
	if reply[0] != 1 {
		return ErrUnavailable
	}
	return nil
}

func readRequest(r io.Reader) ([]string, error) {
	var n uint16
	if binary.Read(r, binary.BigEndian, &n) != nil || n == 0 || n > 4096 {
		return nil, ErrUnavailable
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	var args []string
	if json.Unmarshal(buf, &args) != nil {
		return nil, ErrUnavailable
	}
	_, err := netipc.Parse(args)
	return args, err
}

type Session func(context.Context, []string) error

func Serve(parent context.Context, ln net.Listener, authorized func(net.Conn) bool, run Session) error {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	defer ln.Close()
	slot := make(chan struct{}, 1)
	pending := make(chan struct{}, 8)
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		select {
		case pending <- struct{}{}:
		default:
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-pending }()
			defer c.Close()
			c.SetDeadline(time.Now().Add(4 * time.Second))
			if !authorized(c) {
				return
			}
			args, err := readRequest(c)
			if err != nil {
				return
			}
			select {
			case slot <- struct{}{}:
			case <-ctx.Done():
				return
			case <-time.After(2500 * time.Millisecond):
				c.Write([]byte{2})
				return
			}
			defer func() { <-slot }()
			if _, err = c.Write([]byte{1}); err != nil {
				return
			}
			c.Close()
			if ctx.Err() == nil {
				_ = run(ctx, args)
			}
		}()
	}
}
