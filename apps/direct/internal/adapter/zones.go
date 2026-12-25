package adapter

import (
	"context"
	"encoding/binary"
	"errors"
	"golang.org/x/net/dns/dnsmessage"
	"io"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// Only the per-suffix system resolver uses this loopback socket. No default
// DNS settings or proxy settings are changed. The app selects all aliases.
type zoneServer struct {
	client netipc.Client
	mu     sync.RWMutex
	zones  []string
	udp    *net.UDPConn
	tcp    net.Listener
	dirty  bool
}

func (z *zoneServer) start() error {
	u, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: zonePort})
	if e != nil {
		return e
	}
	t, e := net.Listen("tcp4", u.LocalAddr().String())
	if e != nil {
		u.Close()
		return e
	}
	z.udp, z.tcp = u, t
	slots := make(chan struct{}, 32)
	go func() {
		for {
			buf := make([]byte, 4096)
			n, from, e := u.ReadFromUDP(buf)
			if e != nil {
				return
			}
			if !from.IP.IsLoopback() {
				continue
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					if b := z.answer(buf[:n]); b != nil {
						u.WriteToUDP(b, from)
					}
				}()
			default:
			}
		}
	}()
	go func() {
		for {
			c, e := t.Accept()
			if e != nil {
				return
			}
			if !c.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() {
				c.Close()
				continue
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					defer c.Close()
					c.SetDeadline(time.Now().Add(5 * time.Second))
					var size [2]byte
					if _, e := io.ReadFull(c, size[:]); e != nil {
						return
					}
					n := binary.BigEndian.Uint16(size[:])
					if n > 4096 {
						return
					}
					buf := make([]byte, n)
					if _, e := io.ReadFull(c, buf); e != nil {
						return
					}
					if b := z.answer(buf); b != nil {
						c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
					}
				}()
			default:
				c.Close()
			}
		}
	}()
	return nil
}
func (z *zoneServer) close() {
	if z.dirty {
		for i := 0; i < 3; i++ {
			if _, e := syncZones(nil, 0); e == nil {
				break
			}
		}
	}
	z.stopListeners()
}
func (z *zoneServer) stopListeners() {
	if z.udp != nil {
		z.udp.Close()
		z.tcp.Close()
		z.udp = nil
		z.tcp = nil
	}
}
func (z *zoneServer) sync(want []string) ([]string, error) {
	if len(want) > 64 {
		return nil, errors.New("通配域名数量超限")
	}
	for _, p := range want {
		if !strings.HasPrefix(p, "*.") || !netipc.ValidPattern(p) {
			return nil, errors.New("通配范围无效")
		}
	}
	z.mu.RLock()
	same := slices.Equal(want, z.zones)
	z.mu.RUnlock()
	if same && (!z.dirty || len(want) > 0) {
		return want, nil
	}
	if len(want) > 0 && z.udp == nil {
		if e := z.start(); e != nil {
			return nil, errors.New("本地 DNS 端口不可用")
		}
	}
	port := 0
	if z.udp != nil {
		port = z.udp.LocalAddr().(*net.UDPAddr).Port
	}
	z.dirty = true
	applied, e := syncZones(want, port)
	z.mu.Lock()
	z.zones = slices.Clone(applied)
	z.mu.Unlock()
	z.dirty = len(applied) > 0 || e != nil
	if !z.dirty {
		z.stopListeners()
	}
	return applied, e
}
func (z *zoneServer) lookup(name string) (netip.Addr, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c, e := z.client.Connect(ctx, "lookup")
	if e != nil {
		return netip.Addr{}, false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	if netipc.Write(c, netipc.Message{Query: name}) != nil {
		return netip.Addr{}, false
	}
	m, e := netipc.Read(c)
	if e != nil || m.Kind != "answer" || len(m.Addresses) != 1 {
		return netip.Addr{}, false
	}
	ip := m.Addresses[0].Addr()
	return ip, netipc.Alias(ip)
}
func (z *zoneServer) answer(packet []byte) []byte {
	var msg dnsmessage.Message
	if msg.Unpack(packet) != nil || msg.Response || msg.OpCode != 0 || len(msg.Questions) != 1 {
		return nil
	}
	q := msg.Questions[0]
	if q.Class != dnsmessage.ClassINET {
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
	z.mu.RLock()
	match := slices.ContainsFunc(z.zones, func(pattern string) bool { return netipc.MatchName(pattern, name) })
	apex := slices.Contains(z.zones, "*."+name)
	z.mu.RUnlock()
	res := dnsmessage.Message{Header: dnsmessage.Header{ID: msg.ID, Response: true, RecursionDesired: msg.RecursionDesired, RecursionAvailable: true}, Questions: msg.Questions}
	h := dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, Type: q.Type, TTL: 10}
	switch {
	case match:
		if q.Type == dnsmessage.TypeA {
			ip, ok := z.lookup(name)
			if !ok {
				res.RCode = dnsmessage.RCodeServerFailure
			} else {
				res.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AResource{A: ip.As4()}}}
			}
		}
	case apex:
		// macOS also sends the bare suffix here. Leave that name on the local
		// resolver, never grant it to the peer via a wildcard.
		if q.Type == dnsmessage.TypeA || q.Type == dnsmessage.TypeAAAA {
			ips, err := lookupApex(name)
			if err != nil {
				res.RCode = dnsmessage.RCodeServerFailure
			}
			for _, a := range ips {
				ip := a.Unmap()
				if ip.Is4() && q.Type == dnsmessage.TypeA {
					res.Answers = append(res.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AResource{A: ip.As4()}})
				}
				if ip.Is6() && q.Type == dnsmessage.TypeAAAA {
					res.Answers = append(res.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AAAAResource{AAAA: ip.As16()}})
				}
			}
		}
	default:
		res.RCode = dnsmessage.RCodeRefused
	}
	out, _ := res.Pack()
	return out
}
