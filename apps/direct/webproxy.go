package main

import (
	"bufio"
	"context"
	"errors"
	"golang.org/x/net/proxy"
	"io"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"
)

type proxyRoute struct{ kind, address string }

var errProxy = errors.New("系统代理连接失败或拒绝目标，请检查代理与端口")
var errProxyConfig = errors.New("无法读取系统代理，或代理配置不受支持")
var errPAC = errors.New("暂不支持自动代理脚本（PAC），未尝试直连")

func (p proxyRoute) label() string {
	switch p.kind {
	case "http":
		return "系统代理 · HTTP CONNECT"
	case "socks5":
		return "系统代理 · SOCKS5"
	}
	return "系统直连"
}
func newProxyRoute(kind, host string, port int) (proxyRoute, error) {
	if port < 1 || port > 65535 || (kind != "http" && kind != "socks5") {
		return proxyRoute{}, errProxyConfig
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		if ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || linkxSource(ip) || netipc.Alias(ip) {
			return proxyRoute{}, errProxyConfig
		}
	} else if !validDomain(host) {
		return proxyRoute{}, errProxyConfig
	}
	return proxyRoute{kind, net.JoinHostPort(host, strconv.Itoa(port))}, nil
}

// Parse the current user's WinHTTP static settings. Never fall back to direct
// after a selected proxy fails or when an automatic configuration is required.
func staticProxy(host string, port int, settings, bypass string) (proxyRoute, error) {
	for _, rule := range strings.FieldsFunc(strings.ToLower(bypass), func(r rune) bool { return r == ';' || r == ' ' || r == ',' }) {
		if rule == "<local>" {
			continue
		}
		if ok, _ := path.Match(rule, host); ok {
			return proxyRoute{}, nil
		}
		if ok, _ := path.Match(rule, net.JoinHostPort(host, strconv.Itoa(port))); ok {
			return proxyRoute{}, nil
		}
	}
	scheme := "https"
	if port == 80 {
		scheme = "http"
	}
	values := map[string]string{}
	for _, v := range strings.FieldsFunc(settings, func(r rune) bool { return r == ';' || r == ' ' }) {
		key, value, ok := strings.Cut(v, "=")
		if !ok {
			key, value = "all", v
		}
		if value == "" {
			return proxyRoute{}, errProxyConfig
		}
		values[strings.ToLower(key)] = value
	}
	addr, kind := values[scheme], "http"
	if addr == "" {
		addr = values["all"]
	}
	if addr == "" {
		addr, kind = values["socks"], "socks5"
	}
	if addr == "" {
		return proxyRoute{}, nil
	}
	if strings.HasPrefix(addr, "socks5://") {
		kind = "socks5"
		addr = strings.TrimPrefix(addr, "socks5://")
	} else {
		addr = strings.TrimPrefix(addr, "http://")
	}
	h, p, e := net.SplitHostPort(addr)
	if e != nil {
		return proxyRoute{}, errProxyConfig
	}
	n, _ := strconv.Atoi(p)
	return newProxyRoute(kind, h, n)
}

type bufferedTunnel struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedTunnel) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Conn.Close()
}
func (c *bufferedTunnel) Read(b []byte) (int, error) { return c.reader.Read(b) }
func (p proxyRoute) dial(parent context.Context, addr netip.AddrPort, host string) (net.Conn, error) {
	if !netipc.ValidName(host) || !netipc.ValidPattern(host) || (addr.Port() != 443 && addr.Port() != 80) || !publicDestination(addr.Addr(), currentBindings()) {
		return nil, errProxy
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	dst := net.JoinHostPort(host, strconv.Itoa(int(addr.Port())))
	d := &net.Dialer{}
	if p.kind == "socks5" {
		s, e := proxy.SOCKS5("tcp", p.address, nil, d)
		if e != nil {
			return nil, errProxy
		}
		conn, e := s.(proxy.ContextDialer).DialContext(ctx, "tcp", dst)
		if e != nil {
			return nil, errProxy
		}
		return conn, nil
	}
	if p.kind != "http" {
		return nil, errProxyConfig
	}
	c, e := d.DialContext(ctx, "tcp", p.address)
	if e != nil {
		return nil, errProxy
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)

	_, e = io.WriteString(c, "CONNECT "+dst+" HTTP/1.1\r\nHost: "+dst+"\r\n\r\n")
	if e != nil {
		c.Close()
		return nil, errProxy
	}
	limited := &io.LimitedReader{R: c, N: 16384}
	br := bufio.NewReader(limited)
	resp, e := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if e != nil || resp.StatusCode != 200 || !stop() {
		c.Close()
		return nil, errProxy
	}
	limited.N = 1 << 62
	c.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufferedTunnel{c, br}, nil
	}
	return c, nil
}
