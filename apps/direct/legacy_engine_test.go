package main

import (
	"context"
	"errors"
	"fmt"
	"net"

	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
)

const ctrlName = "linkx-v1/control"
const streamName = "linkx-v1/tcp"

type view struct {
	Side      string `json:"side"`
	Phase     string `json:"phase"`
	Code      string `json:"code"`
	Discovery bool   `json:"discovery"`
	Check     string `json:"check"`
	Until     int64  `json:"until"`
	Target    string `json:"target"`
	Local     string `json:"local"`
	Note      string `json:"note"`
	Outside   bool   `json:"outside"`
	Mapped    bool   `json:"mapped"`
	Active    int    `json:"active"`
	Sent      int64  `json:"sent"`
	Received  int64  `json:"received"`
}

type session struct {
	ctx       context.Context
	cancel    context.CancelFunc
	pc        *webrtc.PeerConnection
	host      bool
	service   target
	dial      func(context.Context) (net.Conn, error)
	slots     chan struct{}
	tx, rx    atomic.Int64
	mu        sync.Mutex
	state     view
	invite    signal
	ctrl      channel
	local     net.Listener
	until     time.Time
	discovery bool
}

func newSession(host bool, service target, outside, loopback bool) (*session, error) {
	return makeSession(host, service, outside, loopback, false)
}

func makeSession(host bool, service target, outside, loopback, discover bool) (*session, error) {
	pc, e := newDirectPC(outside, loopback)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{discovery: discover, ctx: ctx, cancel: cancel, pc: pc, host: host, service: service, dial: service.dial, slots: make(chan struct{}, 16)}
	s.state = view{Side: "guest", Phase: "preparing", Outside: outside}
	if host {
		s.state.Side = "host"
		s.state.Target = service.label()
	}
	s.until = time.Now().Add(pairingTime)
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		switch st {
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			go s.stop("设备连接已断开。请检查两端的网络并重新配对。")
		}
	})
	pc.OnDataChannel(s.incoming)
	go s.watch()
	return s, nil
}

func (s *session) snapshot() view {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.state
	v.Active = len(s.slots)
	v.Sent, v.Received = s.tx.Load(), s.rx.Load()
	v.Until = s.until.Unix()
	return v
}

func (s *session) stop(why string) {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.cancel()
	ln := s.local
	id, discover := s.invite.ID, s.discovery
	s.state = view{Phase: "ended", Side: s.state.Side, Note: why}
	s.mu.Unlock()
	if discover && s.host && id != "" {
		go deleteDiscoveryPair(id)
	}
	if ln != nil {
		ln.Close()
	}
	_ = s.pc.Close()
}

func (s *session) watch() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			s.mu.Lock()
			expired := !time.Now().Before(s.until)
			active := s.state.Phase == "connected"
			s.mu.Unlock()
			if expired {
				s.stop("已到期，连接已关闭。需要继续时请重新配对。")
				return
			}
			if active && s.host && !s.service.unchanged() {
				s.stop("本地网络已变化，已停止共享。")
				return
			}
		}
	}
}

func (s *session) gather(d webrtc.SessionDescription) (webrtc.SessionDescription, error) {
	return gatherDirect(s.ctx, s.pc, d)
}
func (s *session) offer() error {
	dc, e := s.pc.CreateDataChannel(ctrlName, nil)
	if e != nil {
		return e
	}
	s.control(dc)
	d, e := s.pc.CreateOffer(nil)
	if e != nil {
		return e
	}
	d, e = s.gather(d)
	if e != nil {
		return e
	}
	s.mu.Lock()
	id, e := randomID()
	if e != nil {
		s.mu.Unlock()
		return errors.New("无法生成安全的配对码")
	}
	s.invite = signal{id, s.until.Unix(), s.state.Outside, d, ""}
	invite := s.invite
	code, e := encode(invite)
	if e != nil {
		s.mu.Unlock()
		return errors.New("无法编码配对码")
	}
	s.mu.Unlock()
	if s.discovery {
		if e = publishDiscoveryOffer(s.ctx, invite, code); e != nil {
			s.stop("未能发布临时连接信息。")
			return e
		}
		code = discoveryInvite(id)
	}
	// Only expose a copyable invite when a guest can actually fetch it.
	s.mu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.mu.Unlock()
		if s.discovery {
			go deleteDiscoveryPair(id)
		}
		return err
	}
	s.state.Phase, s.state.Code, s.state.Discovery = "invite", code, s.discovery
	s.mu.Unlock()
	if s.discovery {
		go s.waitForDiscoveryAnswer()
	}
	return nil
}

func (s *session) waitForDiscoveryAnswer() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		default:
		}
		s.mu.Lock()
		active := s.discovery && s.host && s.state.Phase == "invite"
		id := s.invite.ID
		s.mu.Unlock()
		if !active || id == "" {
			return
		}
		answer, err := fetchDiscoveryAnswer(s.ctx, id)
		if err == nil {
			if err = s.finish(answer); err != nil {
				s.stop("云端回应信息无效，请重新配对。")
			}
			return
		}
		if !errors.Is(err, errDiscoveryPending) {
			s.note("正在等待回应；云端连接暂时中断时会自动重试。")
		}
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *session) answer(inv signal) error {
	if e := s.pc.SetRemoteDescription(inv.Description); e != nil {
		return invalidCode
	}
	d, e := s.pc.CreateAnswer(nil)
	if e != nil {
		return e
	}
	d, e = s.gather(d)
	if e != nil {
		return e
	}
	reply := signal{inv.ID, inv.Expires, inv.Remote, d, ""}
	code, e := encode(reply)
	if e != nil {
		return errors.New("无法编码回应码")
	}
	s.mu.Lock()
	s.invite = inv
	s.until = time.Unix(inv.Expires, 0)
	s.state.Phase = "reply"
	s.state.Code = code
	s.state.Check = checkCode(inv, reply)
	s.mu.Unlock()
	if s.discovery {
		if e = publishDiscoveryAnswer(s.ctx, inv.ID, code); e != nil {
			s.stop("回应信息未能提交到发现服务。")
			return e
		}
		s.mu.Lock()
		s.state.Code = ""
		s.state.Discovery = true
		if s.state.Phase == "reply" {
			s.state.Note = "回应已提交，等待共享端建立直连。"
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *session) finish(code string) error {
	v, e := decode(code, webrtc.SDPTypeAnswer)
	if e != nil {
		return e
	}
	s.mu.Lock()
	if s.state.Phase != "invite" || !s.host || v.ID != s.invite.ID || v.Expires != s.invite.Expires || v.Remote != s.invite.Remote {
		s.mu.Unlock()
		return errors.New("回应码与本次邀请不匹配")
	}
	s.state.Phase = "connecting"
	s.state.Check = checkCode(s.invite, v)
	s.state.Code = ""
	s.mu.Unlock()
	if s.pc.SetRemoteDescription(v.Description) != nil {
		s.stop("回应码不可用，请重新配对。")
		return invalidCode
	}
	if s.discovery {
		go deleteDiscoveryPair(v.ID)
	}
	return nil
}

func (s *session) incoming(dc *webrtc.DataChannel) {
	if !s.host && dc.Label() == ctrlName {
		s.control(dc)
		return
	}
	if s.host && dc.Label() == streamName {
		dc.OnOpen(func() {
			raw, e := dc.DetachWithDeadline()
			if e != nil {
				dc.Close()
				return
			}
			go s.handleShared(raw)
		})
		return
	}
	dc.OnOpen(func() { dc.Close() })
}

func (s *session) control(dc *webrtc.DataChannel) {
	dc.OnOpen(func() {
		raw, e := dc.DetachWithDeadline()
		if e != nil {
			go s.stop("无法建立控制通道")
			return
		}
		s.mu.Lock()
		if s.ctx.Err() != nil || s.ctrl != nil || s.state.Check == "" {
			s.mu.Unlock()
			raw.Close()
			return
		}
		s.ctrl = raw
		s.state.Code = ""
		s.state.Note = ""
		s.state.Phase = "verify"
		s.until = time.Now().Add(pairingTime)
		s.mu.Unlock()
		go s.readControl(raw)
	})
}

func (s *session) approve(check string) error {
	s.mu.Lock()
	if !s.host || s.state.Phase != "verify" || check == "" || check != s.state.Check || !time.Now().Before(s.until) {
		s.mu.Unlock()
		return errors.New("核对码已失效，请重新配对")
	}
	if !s.service.unchanged() {
		s.mu.Unlock()
		s.stop("本地网络已变化，请重新配对。")
		return errors.New("本地网络已变化")
	}
	s.state.Check, s.state.Note = "", ""
	s.state.Phase = "connected"
	s.until = time.Now().Add(shareTime)
	msg := "allow:tcp"
	if !s.service.addr.IsValid() {
		msg = "allow:demo"
	}
	c := s.ctrl
	s.mu.Unlock()
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, e := c.Write([]byte(msg)); e != nil {
		s.stop("未能发送授权，连接已关闭")
		return errors.New("未能发送授权")
	}
	return nil
}

func (s *session) readControl(c channel) {
	defer s.stop("对端已关闭连接或控制通道中断。")
	buf := make([]byte, 64)
	if !s.host {
		n, e := c.Read(buf)
		if e != nil {
			return
		}
		mode := string(buf[:n])
		if mode != "allow:demo" && mode != "allow:tcp" {
			return
		}
		ln, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			s.stop("无法在本机创建访问入口。")
			return
		}
		s.mu.Lock()
		if s.ctx.Err() != nil || s.state.Phase != "verify" || !time.Now().Before(s.until) {
			s.mu.Unlock()
			ln.Close()
			return
		}
		s.local = ln
		s.state.Local = ln.Addr().String()
		s.state.Target = "远程 TCP 服务"
		if mode == "allow:demo" {
			s.state.Target = "LinkX 内置测试页"
		}
		s.state.Check, s.state.Note = "", ""
		s.state.Phase = "connected"
		s.until = time.Now().Add(shareTime)
		s.mu.Unlock()
		go s.accept(ln)
	}
	// No other control messages are supported in this version.
	_, _ = c.Read(buf)
}

func (s *session) authorized() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx.Err() == nil && s.state.Phase == "connected" && time.Now().Before(s.until)
}

func (s *session) note(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() == nil {
		s.state.Note = msg
	}
}

func (s *session) takeSlot() bool {
	if !s.authorized() {
		return false
	}
	select {
	case s.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *session) handleShared(raw channel) {
	defer raw.Close()
	if !s.takeSlot() {
		return
	}
	defer func() { <-s.slots }()
	c, e := s.dial(s.ctx)
	if e != nil {
		s.note("共享服务连接失败，请检查地址、端口和服务运行状态。")
		raw.Write([]byte{0})
		return
	}
	defer c.Close()
	if !s.authorized() {
		return
	}
	if _, e = raw.Write([]byte{1}); e != nil {
		return
	}
	s.note("")
	s.bridge(raw, c)
}

func (s *session) accept(ln net.Listener) {
	for {
		c, e := ln.Accept()
		if e != nil {
			return
		}
		if !s.takeSlot() {
			c.Close()
			continue
		}
		go s.openStream(c)
	}
}

func (s *session) openStream(c net.Conn) {
	defer c.Close()
	defer func() { <-s.slots }()
	dc, e := s.pc.CreateDataChannel(streamName, nil)
	if e != nil {
		s.note("新建连接失败，请重试。")
		return
	}
	defer dc.Close()
	ready := make(chan channel, 1)
	dc.OnOpen(func() {
		raw, _ := dc.DetachWithDeadline()
		ready <- raw
	})
	var raw channel
	select {
	case raw = <-ready:
	case <-time.After(12 * time.Second):
		s.note("等待共享端超时。")
		return
	case <-s.ctx.Done():
		return
	}
	if raw == nil {
		return
	}
	defer raw.Close()
	buf := make([]byte, 8)
	raw.SetReadDeadline(time.Now().Add(10 * time.Second))
	n, e := raw.Read(buf)
	if e != nil || n != 1 || buf[0] != 1 {
		s.note("共享端未能连接目标服务，请在共享端检查地址和端口。")
		return
	}
	raw.SetReadDeadline(time.Time{})
	s.note("")
	s.bridge(raw, c)
}

func (s *session) bridge(raw channel, c net.Conn) { bridge(s.ctx, raw, c, &s.tx, &s.rx) }
func (s *session) info() string                   { return fmt.Sprintf("%s: %s", s.snapshot().Side, s.snapshot().Phase) }
