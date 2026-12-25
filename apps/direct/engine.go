package main

import (
	"context"
	"errors"
	"io"
	"linkx.local/direct/internal/drain"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"linkx.local/direct/internal/easytier"
)

type channel interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

func newDirectPC(outside, loopback bool) (*webrtc.PeerConnection, error) {
	return directPC(outside, loopback, false)
}
func directPC(outside, loopback, blockRemote bool) (*webrtc.PeerConnection, error) {
	var se webrtc.SettingEngine
	se.DetachDataChannels()
	se.EnableDataChannelBlockWrite(true)
	se.SetSCTPMaxMessageSize(16384)
	se.SetSCTPMaxReceiveBufferSize(1 << 20)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetSTUNGatherTimeout(4 * time.Second)
	se.SetICETimeouts(12*time.Second, pairingTime, 3*time.Second)
	se.SetIncludeLoopbackCandidate(loopback)
	allowed := func(ip net.IP) bool {
		if loopback {
			return ip.IsLoopback()
		}
		// Never use our own point-to-point adapter as an ICE candidate.
		if v := ip.To4(); v != nil && v[0] == 198 && v[1] == 19 && v[3] == 1 {
			return false
		}
		return ip.IsGlobalUnicast() && (outside || ip.IsPrivate())
	}
	se.SetIPFilter(allowed)
	se.SetRemoteIPFilter(func(ip net.IP) bool { return !blockRemote && allowed(ip) })
	cfg := webrtc.Configuration{}
	if outside {
		cfg.ICEServers = []webrtc.ICEServer{{URLs: []string{"stun:" + easytier.LinkXSTUN, "stun:" + easytier.CloudflareSTUN}}}
	}
	pc, e := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(cfg)
	if e != nil {
		return nil, errors.New("无法初始化直连组件")
	}
	return pc, nil
}
func gatherDirect(ctx context.Context, pc *webrtc.PeerConnection, d webrtc.SessionDescription) (webrtc.SessionDescription, error) {
	done := webrtc.GatheringCompletePromise(pc)
	// The two STUN requests run concurrently. Once a public mapping arrives,
	// allow time for another interface without waiting for a blocked server.
	mapped := make(chan struct{}, 1)
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil && c.Typ == webrtc.ICECandidateTypeSrflx {
			select {
			case mapped <- struct{}{}:
			default:
			}
		}
	})
	if e := pc.SetLocalDescription(d); e != nil {
		return d, e
	}
	select {
	case <-done:
	case <-mapped:
		select {
		case <-done:
		case <-time.After(120 * time.Millisecond):
		case <-ctx.Done():
			return d, errors.New("已取消")
		}
	case <-time.After(1500 * time.Millisecond):
		// Do not wait for an unreachable STUN server if host candidates exist.
		if desc := pc.LocalDescription(); desc == nil || !strings.Contains(desc.SDP, "a=candidate:") {
			select {
			case <-done:
			case <-mapped:
			case <-time.After(4 * time.Second):
				return d, errors.New("收集网络地址超时，请检查网络后重试")
			case <-ctx.Done():
				return d, ctx.Err()
			}
		}
	case <-ctx.Done():
		return d, errors.New("已取消")
	}
	desc := pc.LocalDescription()
	if desc == nil || !strings.Contains(desc.SDP, "a=candidate:") {
		return d, errors.New("没有可用的网络地址，请检查网卡和网络模式")
	}
	return *desc, nil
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
