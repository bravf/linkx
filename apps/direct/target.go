package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Targets are constructed locally after the sharing computer checks the grant.
type target struct {
	next        *target
	publicName  bool
	websiteHost string
	follow      bool
	proxy       proxyRoute
	endpoint    bool
	stamp       string
	addr        netip.AddrPort
	source      netip.Prefix
	iface       int
}

func (t target) label() string {
	if !t.addr.IsValid() {
		return "LinkX 内置测试页"
	}
	return t.addr.String()
}

type binding struct {
	netip.Prefix
	index int
}

func bindings() []binding {
	list, _ := net.Interfaces()
	var out []binding
	for _, i := range list {
		if i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		ips, _ := i.Addrs()
		for _, ip := range ips {
			p, e := netip.ParsePrefix(ip.String())
			if e == nil && p.Addr().Is4() {
				out = append(out, binding{p, i.Index})
			}
		}
	}
	return out
}

func selectTarget(host string, port int, nets []binding) (target, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil || !ip.Is4() || !ip.IsPrivate() || port < 1 || port > 65535 {
		return target{}, errors.New("请填写局域网设备的单个私有 IPv4 地址和 1–65535 的 TCP 端口")
	}
	var best binding
	for _, b := range nets {
		if ip == b.Addr() {
			return target{}, errors.New("请填写另一台局域网设备的地址")
		}
		if b.Addr().IsPrivate() && b.Contains(ip) && b.Bits() > best.Bits() {
			best = b
		}
	}
	if !best.IsValid() {
		return target{}, errors.New("地址不在当前电脑直连的局域网段内，请检查网络和 IP")
	}
	if best.Bits() <= 30 {
		mask := net.CIDRMask(best.Bits(), 32)
		v := best.Masked().Addr().As4()
		for i := range v {
			v[i] |= ^mask[i]
		}
		if ip == best.Masked().Addr() || ip == netip.AddrFrom4(v) {
			return target{}, errors.New("不能共享网络地址或广播地址")
		}
	}
	return target{addr: netip.AddrPortFrom(ip, uint16(port)), source: best.Prefix, iface: best.index}, nil
}

func (t target) unchanged() bool {
	if !t.addr.IsValid() {
		return true
	}
	if strings.HasPrefix(t.stamp, "route1:") {
		nets := currentBindings()
		if t.publicName && !publicDestination(t.addr.Addr(), nets) {
			return false
		}
		b, e := selectedSource(t.addr, nets, t.endpoint)
		return e == nil && sourceStamp(b) == t.stamp
	}
	if t.stamp != "" {
		nets := currentBindings()
		return t.stamp == networkStamp(nets) && usableHost(t.addr.Addr(), nets)
	}
	cur, err := selectTarget(t.addr.Addr().String(), int(t.addr.Port()), bindings())
	return err == nil && cur == t
}

func (t target) dial(ctx context.Context) (net.Conn, error) {
	if t.next != nil && t.proxy.kind == "" {
		return raceTargets(ctx, &t, target.dialOne)
	}
	return t.dialOne(ctx)
}
func (t target) dialOne(ctx context.Context) (net.Conn, error) {
	if t.proxy.kind != "" {
		return t.proxy.dial(ctx, t.addr, t.websiteHost)
	}
	if !t.addr.IsValid() {
		local, page := net.Pipe()
		go serveDemo(page)
		return local, nil
	}
	if !t.unchanged() {
		return nil, errors.New("本地网卡或 IP 范围已经改变，请重新确认共享")
	}
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(t.source.Addr(), 0))}
	family := "tcp4"
	if t.addr.Addr().Is6() {
		family = "tcp6"
	}
	return d.DialContext(ctx, family, t.addr.String())
}

const demoPage = `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>LinkX · 直连成功</title><body style="background:#12243e;color:#eff6ff;font:16px/1.7 system-ui;padding:10vw"><b style="color:#87b8ff">LinkX &nbsp; / &nbsp; DIRECT</b><h1>两台设备已直连</h1><p>这个页面由共享端实时返回。现在可以断开连接，再选择局域网中的 TCP 服务。</p><small>内置测试页 · 未开放局域网服务</small></body></html>`

// The isolated load harness substitutes deterministic payloads at test startup.
var demoResponse = func(_ []byte) string { return demoPage }
var demoTimeout = 10 * time.Second

func serveDemo(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(demoTimeout))
	line := make([]byte, 0, 8192)
	buf := make([]byte, 1024)
	for len(line) < 8192 {
		n, e := c.Read(buf)
		if e != nil {
			return
		}
		line = append(line, buf[:n]...)
		if strings.Contains(string(line), "\r\n\r\n") {
			if !strings.HasPrefix(string(line), "GET ") {
				return
			}
			body := demoResponse(line)
			fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: %s\r\nCache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\nConnection: close\r\n\r\n", strconv.Itoa(len(body)))
			io.WriteString(c, body)
			return
		}
	}
}

// Race only TCP establishment. No application bytes are released until
// one winner has been selected. Losing sockets are closed by their owners.
func raceTargets(parent context.Context, next *target, dial func(target, context.Context) (net.Conn, error)) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	type result struct {
		c   net.Conn
		err error
	}
	results := make(chan result)
	active := 0
	var last error
	timer := time.NewTimer(0)
	defer timer.Stop()
	for next != nil || active > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			if next == nil || active >= 4 {
				continue
			}
			t := *next
			next = t.next
			t.next = nil
			active++
			go func() {
				c, err := dial(t, ctx)
				select {
				case results <- result{c, err}:
				case <-ctx.Done():
					if c != nil {
						c.Close()
					}
				}
			}()
			if next != nil {
				timer.Reset(250 * time.Millisecond)
			}
		case r := <-results:
			active--
			if r.err == nil {
				if ctx.Err() != nil {
					r.c.Close()
					return nil, ctx.Err()
				}
				return r.c, nil
			}
			last = r.err
			if next != nil {
				timer.Reset(0)
			}
		}
	}
	return nil, last
}
