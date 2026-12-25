// linkx-network owns one temporary adapter. No public listener, device keys
// or access to discovery. Its lifetime is bound to the app control socket.
package adapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"linkx.local/direct/internal/drain"
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
	"linkx.local/direct/internal/netipc"
)

type Adapter interface {
	tun.Device
	Add(netip.Prefix) error
	Remove(netip.Prefix) error
}
type router struct {
	writeMu      sync.Mutex
	packet       func(context.Context, string, netip.AddrPort) (net.Conn, error)
	extra        map[*flow]string
	echoSlots    chan struct{}
	ctx          context.Context
	cancel       context.CancelFunc
	dev          Adapter
	ep           *channel.Endpoint
	stack        *stack.Stack
	configured   map[netip.Prefix]bool
	warning      string
	namesDirty   bool
	mu           sync.Mutex
	scopes       []netipc.Scope
	local        []netip.Prefix
	flows        map[*flow]struct{}
	connectLocal func(context.Context, netip.AddrPort) (net.Conn, error)
	connect      func(context.Context, netip.AddrPort) (net.Conn, error)
	slots        chan struct{}
	source       netip.Addr
}

func newRouter(dev Adapter, source netip.Addr, connect func(context.Context, netip.AddrPort) (net.Conn, error)) (*router, error) {
	s := stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol}})
	ep := channel.New(512, netipc.MTU, "")
	if e := s.CreateNIC(1, ep); e != nil {
		return nil, errors.New(e.String())
	}
	s.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: 1})
	s.AddRoute(tcpip.Route{Destination: header.IPv6EmptySubnet, NIC: 1})
	ctx, cancel := context.WithCancel(context.Background())
	r := &router{extra: make(map[*flow]string), echoSlots: make(chan struct{}, 8), ctx: ctx, cancel: cancel, dev: dev, ep: ep, stack: s, configured: map[netip.Prefix]bool{}, flows: map[*flow]struct{}{}, connect: connect, slots: make(chan struct{}, 256), source: source}
	if err := s.SetPromiscuousMode(1, true); err != nil {
		cancel()
		s.Close()
		return nil, errors.New(err.String())
	}
	if err := s.SetSpoofing(1, true); err != nil {
		cancel()
		s.Close()
		return nil, errors.New(err.String())
	}
	forwarder := tcp.NewForwarder(s, 0, 256, r.accept)
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, forwarder.HandlePacket)
	uf := udp.NewForwarder(s, r.acceptPacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, uf.HandlePacket)
	return r, nil
}
func (r *router) close() {
	r.cancel()
	// Retry transient file sharing conflicts during a normal shutdown.
	for i := 0; i < 3 && r.namesDirty; i++ {
		if i > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		r.publishNames(nil)
	}
	for ip := range r.configured {
		_ = r.dev.Remove(ip)
	}
	r.dev.Close()
	r.stack.Close()
	r.ep.Close()
}

type flow struct {
	local  bool
	addr   netip.AddrPort
	cancel context.CancelFunc
}

// Keep local dispatch separate from remote grants, including during route changes.
func (r *router) path(a netip.AddrPort) (allowed, local bool) {
	return r.pathFor(a, "")
}
func (r *router) pathFor(a netip.AddrPort, proto string) (allowed, local bool) {
	for _, s := range r.scopes {
		if s.Protocol == proto && s.Accept(a, r.local) {
			return true, false
		}
		if r.connectLocal != nil && proto != "ping" && s.LocalFor(a, r.local, proto) {
			local = true
		}
	}
	return local, local
}
func (r *router) allowed(a netip.AddrPort) bool { ok, _ := r.path(a); return ok }
func (r *router) sync(scopes []netipc.Scope, local []netip.Prefix) error {
	if len(scopes) > netipc.MaxServices {
		return errors.New("共享数量超出上限")
	}
	want := map[netip.Prefix]bool{}
	var permitted []netipc.Scope
	names := map[string]netip.Addr{}
	ips := map[netip.Addr]string{}
	for _, s := range scopes {
		if !s.Valid() {
			return errors.New("无效的地址或服务白名单")
		}
		if s.Name != "" {
			ip := s.Prefix.Addr()
			if (names[s.Name].IsValid() && names[s.Name] != ip) || (ips[ip] != "" && ips[ip] != s.Name) {
				return errors.New("域名映射冲突")
			}
			names[s.Name] = ip
			ips[ip] = s.Name
		}
		parts := s.Parts(local)
		if len(parts) == 0 {
			continue
		}
		permitted = append(permitted, s)
		for _, p := range parts {
			want[p] = true
		}
	}
	// Keep independent, explicit child routes even if a parent is also
	// requested. A failed parent must not remove a working host route.
	// Revoke before touching the OS. A route that cannot be removed must
	// never keep its old permissions. Retry failed changes on the next sync.
	r.warning = ""
	var retained []netipc.Scope
	next := make(map[netipc.Scope]bool, len(permitted))
	for _, sc := range permitted {
		next[sc] = true
	}
	for _, sc := range r.scopes {
		if next[sc] {
			retained = append(retained, sc)
		}
	}
	r.setPolicy(retained, local)
	for p := range r.configured {
		if !want[p] {
			if e := r.dev.Remove(p); e != nil {
				r.warning = fmt.Sprintf("旧路由 %s 清理失败，已停止转发并将重试", p)
				continue
			}
			delete(r.configured, p)
		}
	}
	for p := range want {
		if !r.configured[p] {
			if e := r.dev.Add(p); e != nil {
				r.warning = fmt.Sprintf("路由 %s 接入失败，将自动重试", p)
				continue
			}
			r.configured[p] = true
		}
	}
	// A larger prefix may have subsumed several smaller ones. Report a
	// scope as active only when every non-local part is actually installed.
	active := make([]netipc.Scope, 0, len(permitted))
	for _, sc := range permitted {
		ok := true
		for _, part := range sc.Parts(local) {
			covered := false
			for bits := part.Bits(); bits >= 8; bits-- {
				p := netip.PrefixFrom(part.Addr(), bits).Masked()
				if want[p] && r.configured[p] {
					covered = true
					break
				}
			}
			if !covered {
				ok = false
				break
			}
		}
		if ok {
			active = append(active, sc)
		}
	}
	r.setPolicy(r.publishNames(active), local)
	return nil
}

func (r *router) setPolicy(scopes []netipc.Scope, local []netip.Prefix) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scopes, r.local = scopes, local
	for f := range r.flows {
		if ok, local := r.pathFor(f.addr, r.extra[f]); !ok || local != f.local {
			f.cancel()
		}
	}
}
func (r *router) accept(req *tcp.ForwarderRequest) {
	id := req.ID()
	a := id.Local
	r.mu.Lock()
	ok, local := r.path(a)
	if !ok || id.Remote.Addr() != r.source && id.Remote.Addr() != netipc.Source6(r.source) || r.ctx.Err() != nil {
		r.mu.Unlock()
		req.Complete(true)
		return
	}
	select {
	case r.slots <- struct{}{}:
	default:
		r.mu.Unlock()
		req.Complete(true)
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	f := &flow{local, a, cancel}
	r.flows[f] = struct{}{}
	r.mu.Unlock()
	defer func() { cancel(); r.mu.Lock(); delete(r.flows, f); r.mu.Unlock(); <-r.slots }()
	var wq waiter.Queue
	ep, e := req.CreateEndpoint(&wq)
	req.Complete(e != nil)
	if e != nil {
		return
	}
	c := gonet.NewTCPConn(&wq, ep)
	defer c.Close()
	connect := r.connect
	if local {
		connect = r.connectLocal
	}
	remote, err := connect(ctx, a)
	if err != nil {
		return
	}
	defer remote.Close()
	stop := context.AfterFunc(ctx, func() { c.Close(); remote.Close() })
	defer stop()
	var progress drain.Progress
	done := make(chan struct{}, 2)
	copyOne := func(dst, src net.Conn) {
		_, err := io.Copy(progressWriter{dst, &progress}, src)
		if half, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			err = half.CloseWrite()
		}
		if err != nil {
			cancel()
		}
		done <- struct{}{}
	}
	go copyOne(remote, c)
	go copyOne(c, remote)
	<-done
	progress.Wait(ctx, done, drain.Idle)
}

type progressWriter struct {
	dst      io.Writer
	progress *drain.Progress
}

func (w progressWriter) Write(b []byte) (int, error) {
	n, e := w.dst.Write(b)
	w.progress.Add(n)
	return n, e
}
func (r *router) pumpIn() {
	defer r.cancel()
	sizes := make([]int, 1)
	buf := [][]byte{make([]byte, 65540)}
	for {
		n, e := r.dev.Read(buf, sizes, 4)
		if e != nil {
			return
		}
		if n < 1 || sizes[0] < 20 {
			continue
		}
		raw := buf[0][4 : 4+sizes[0]]
		proto := ipv4.ProtocolNumber
		switch raw[0] >> 4 {
		case 4:
			if netip.AddrFrom4([4]byte(raw[12:16])) != r.source {
				continue
			}
			if raw[9] == 1 {
				r.echo(raw)
				continue
			}
			if raw[9] != 6 && raw[9] != 17 {
				continue
			}
		case 6:
			if len(raw) < 40 || (raw[6] != 6 && raw[6] != 17 && raw[6] != 44) || netip.AddrFrom16([16]byte(raw[8:24])) != netipc.Source6(r.source) {
				continue
			}
			proto = ipv6.ProtocolNumber
		default:
			continue
		}
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(raw)})
		r.ep.InjectInbound(proto, pkt)
		pkt.DecRef()
	}
}
func (r *router) pumpOut() {
	defer r.cancel()
	raw := make([]byte, 4, netipc.MTU+4)
	batch := make([][]byte, 1)
	for {
		pkt := r.ep.ReadContext(r.ctx)
		if pkt == nil {
			return
		}
		raw = raw[:4]
		clear(raw)
		for _, s := range pkt.AsSlices() {
			raw = append(raw, s...)
		}
		pkt.DecRef()
		batch[0] = raw
		r.writeMu.Lock()
		_, e := r.dev.Write(batch, 4)
		r.writeMu.Unlock()
		if e != nil {
			return
		}
	}
}
func sourceFor(local []netip.Prefix) (netip.Addr, error) {
	for i := 1; i < 255; i++ {
		a := netip.AddrFrom4([4]byte{198, 19, byte(i), 1})
		ok := true
		for _, p := range local {
			if p.Contains(a) || p.Contains(netipc.Source6(a)) {
				ok = false
				break
			}
		}
		if ok {
			return a, nil
		}
	}
	return netip.Addr{}, errors.New("虚拟网卡地址冲突")
}
func Run(args []string, create func(netip.Addr) (Adapter, error)) error {
	return RunContext(context.Background(), args, create)
}
func RunContext(ctx context.Context, args []string, create func(netip.Addr) (Adapter, error)) error {
	client, e := netipc.Parse(args)
	if e != nil {
		return e
	}
	ctrl, e := client.Connect(ctx, "control")
	if e != nil {
		return e
	}
	defer ctrl.Close()
	end := context.AfterFunc(ctx, func() { ctrl.Close() })
	defer end()
	fail := func(err error) error {
		_ = netipc.Write(ctrl, netipc.Message{Kind: "failed", Error: err.Error()})
		return err
	}
	source, e := sourceFor(netipc.LocalNetworks())
	if e != nil {
		return fail(e)
	}
	dev, e := create(source)
	if e != nil {
		return fail(e)
	}
	r, e := newRouter(dev, source, func(ctx context.Context, a netip.AddrPort) (net.Conn, error) { return client.Connect(ctx, "stream", a) })
	if e != nil {
		dev.Close()
		return fail(e)
	}
	defer r.close()
	r.packet = func(ctx context.Context, kind string, a netip.AddrPort) (net.Conn, error) {
		return client.Connect(ctx, kind, a)
	}
	r.connectLocal = func(ctx context.Context, a netip.AddrPort) (net.Conn, error) { return client.Connect(ctx, "local", a) }
	// Test adapters do not own the computer's DNS configuration.
	_, nativeDNS := dev.(interface{ systemDNS() })
	dns := &zoneServer{client: client, dirty: nativeDNS}
	defer dns.close()
	// Remove only our own marked lines left by an unclean exit.
	_, r.namesDirty = dev.(nameWriter)
	go func() {
		for range dev.Events() {
		}
	}()
	go r.pumpIn()
	go r.pumpOut()
	stop := context.AfterFunc(r.ctx, func() { ctrl.Close() })
	defer stop()
	for {
		ctrl.SetDeadline(time.Now().Add(18 * time.Second))
		msg, e := netipc.Read(ctrl)
		if e != nil {
			return e
		}
		if msg.Kind != "routes" {
			return errors.New("invalid control message")
		}
		if e = r.sync(msg.Scopes, netipc.LocalNetworks()); e != nil {
			return fail(e)
		}
		var zones []string
		var err error
		if nativeDNS {
			zones, err = dns.sync(msg.Zones)
		} else if mock, ok := dev.(interface{ SyncZones([]string) []string }); ok {
			zones = mock.SyncZones(msg.Zones)
		}
		if err != nil {
			r.warning = "通配域名接入失败，请检查本机 DNS 设置、端口占用及权限。" + err.Error()
		}
		active := netipc.Message{Packets: true, Kind: "ready", Scopes: r.scopes, Error: r.warning, Zones: zones}
		if e = netipc.Write(ctrl, active); e != nil {
			return e
		}
	}
}
