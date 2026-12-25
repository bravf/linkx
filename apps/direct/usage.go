package main

import (
	"context"
	"net"
	"sync/atomic"
	"time"
)

// Count only payload at the sharing endpoint, before compression. The
// five-second rolling window doesn't depend on desktop polling frequency.
type usageView struct {
	Recent bool  `json:"recent"`
	Open   int32 `json:"open"`
	Upload int64 `json:"upload"`
}
type usageBucket struct {
	second int64
	up     atomic.Int64
}
type sharingUsage struct {
	last    atomic.Int64
	streams atomic.Int32
	window  [6]atomic.Pointer[usageBucket]
}

func (u *sharingUsage) start() func() { u.streams.Add(1); return func() { u.streams.Add(-1) } }
func (u *sharingUsage) add(size int, upload bool) {
	if size <= 0 {
		return
	}
	now := time.Now()
	u.last.Store(now.UnixMilli())
	if !upload {
		return
	}
	sec := now.Unix()
	slot := &u.window[sec%6]
	for {
		b := slot.Load()
		if b != nil && b.second == sec {
			b.up.Add(int64(size))
			return
		}
		if b != nil && b.second > sec {
			return
		}
		fresh := &usageBucket{second: sec}
		fresh.up.Store(int64(size))
		if slot.CompareAndSwap(b, fresh) {
			return
		}
	}
}
func (u *sharingUsage) snapshot(now time.Time) usageView {
	last := u.last.Load()
	result := usageView{Recent: last > 0 && now.UnixMilli()-last < 10000, Open: u.streams.Load()}
	var total int64
	for i := range u.window {
		if b := u.window[i].Load(); b != nil && b.second > now.Unix()-5 && b.second <= now.Unix() {
			total += b.up.Load()
		}
	}
	result.Upload = total / 5
	return result
}

type usageConn struct {
	net.Conn
	usage *sharingUsage
	ctx   context.Context
	link  *link
}

func (c *usageConn) Read(p []byte) (int, error) {
	n, e := c.Conn.Read(p)
	if err := c.link.schedule(c.ctx, n, false); err != nil {
		return 0, err
	}
	c.usage.add(n, true)
	return n, e
}
func (c *usageConn) Write(p []byte) (int, error) {
	n, e := c.Conn.Write(p)
	c.usage.add(n, false)
	return n, e
}
func (c *usageConn) CloseWrite() error {
	if x, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return x.CloseWrite()
	}
	return c.Conn.Close()
}
