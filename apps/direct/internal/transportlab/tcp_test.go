//go:build linkx_et_test && cgo && (darwin || windows)

package transportlab

import (
	"net"
	"os"
	"testing"
	"time"
)

func (s *sim) stream(t *testing.T) (uint16, uint16) {
	listen := func() net.Listener {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		return l
	}
	h := listen()
	addr := h.Addr()
	h.Close()
	l := listen()
	t.Cleanup(func() { l.Close() })
	go func() {
		a, e := l.Accept()
		if e != nil {
			return
		}
		b, e := net.DialTimeout("tcp4", addr.String(), time.Second)
		if e != nil {
			a.Close()
			return
		}
		go s.pipe(a, b, false)
		s.pipe(b, a, true)
	}()
	return uint16(addr.(*net.TCPAddr).Port), uint16(l.Addr().(*net.TCPAddr).Port)
}
func (s *sim) pipe(a, b net.Conn, down bool) {
	q := make(chan packet, 8192)
	go func() {
		defer a.Close()
		defer b.Close()
		for p := range q {
			if d := time.Until(p.due); d > 0 {
				time.Sleep(d)
			}
			if n, e := b.Write(p.data); e != nil || n != len(p.data) {
				if s.loss.Load() >= 0 {
					s.fail.Add(1)
				}
				return
			}
		}
	}()
	defer close(q)
	next := time.Now()
	bytes := 0
	for {
		var data [4096]byte
		n, e := a.Read(data[:])
		if e != nil || n == 0 {
			return
		}
		now := time.Now()
		if next.Before(now) {
			next = now
		}
		if down && s.loss.Load() >= 0 {
			s.large.Add(int64(n))
			bytes += n
			if d := s.loss.Load(); d > 0 && bytes >= 192*1024 {
				next = next.Add(time.Duration(d) * time.Millisecond)
				bytes -= 192 * 1024
				s.drop.Add(1)
			}
		}
		if os.Getenv("OUTER") == "relay" && down {
			next = next.Add(time.Duration(n) * time.Second / (1 << 20))
		} else {
			next = next.Add(time.Duration(n * 8 * 1000 / 25))
		}
		s.tx.Add(1)
		q <- packet{nil, data[:n], next.Add(24 * time.Millisecond)}
	}
}

func (s *sim) relayLeg(t *testing.T, port uint16) uint16 {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		a, e := l.Accept()
		if e != nil {
			return
		}
		b, e := net.DialTCP("tcp4", nil, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
		if e != nil {
			a.Close()
			return
		}
		go s.pipe(a, b, false)
		s.pipe(b, a, true)
	}()
	return uint16(l.Addr().(*net.TCPAddr).Port)
}
