package main

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/pion/webrtc/v4"
)

type request struct {
	Action  string `json:"action"`
	Side    string `json:"side"`
	ID      uint64 `json:"id"`
	Code    string `json:"code"`
	IP      string `json:"ip"`
	Port    int    `json:"port"`
	Demo    bool   `json:"demo"`
	Outside bool   `json:"outside"`
}
type entry struct {
	id      uint64
	session *session
	ctx     context.Context
	cancel  context.CancelFunc
	failure string
}
type connection struct {
	ID uint64 `json:"id"`
	view
}
type dashboard struct {
	Host     *connection `json:"host"`
	Guest    *connection `json:"guest"`
	Revision uint64      `json:"revision"`
	Error    string      `json:"error,omitempty"`
}
type desktop struct {
	mu          sync.Mutex
	host, guest *entry
	revision    uint64
	loopback    bool // only enabled by the in-process integration tests
}

func (e *entry) snapshot(side string) *connection {
	if e == nil {
		return nil
	}
	v := view{Phase: "preparing", Side: side}
	if e.failure != "" {
		v.Phase, v.Note = "ended", e.failure
	} else if e.session != nil {
		v = e.session.snapshot()
	}
	return &connection{e.id, v}
}
func (e *entry) close() {
	if e == nil {
		return
	}
	e.cancel()
	if e.session != nil {
		e.session.stop("连接已停止。")
	}
}

func (d *desktop) dispatch(req request) (out dashboard) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.revision++
	defer func() {
		out.Host = d.host.snapshot("host")
		out.Guest = d.guest.snapshot("guest")
		out.Revision = d.revision
	}()
	if req.Action == "state" {
		return
	}
	if req.Action == "shutdown" {
		d.host.close()
		d.guest.close()
		d.host, d.guest = nil, nil
		return
	}
	slot := &d.guest
	if req.Side == "host" {
		slot = &d.host
	} else if req.Side != "guest" {
		out.Error = "请选择访问或共享。"
		return
	}
	old := *slot
	if req.Action == "start" {
		if old != nil && old.snapshot(req.Side).Phase != "ended" {
			out.Error = "请先结束这个方向的连接。"
			return
		}
		if req.Side == "guest" {
			req.Code = strings.Join(strings.Fields(req.Code), "")
			if _, cloud, err := parseDiscoveryInvite(req.Code); err != nil || !cloud {
				out.Error = invalidCode.Error()
				return
			}
			if h := d.host.snapshot("host"); h != nil && h.Code == req.Code {
				out.Error = "这是本机生成的连接码，请在另一台电脑上输入。"
				return
			}
		}
		old.close()
		ctx, cancel := context.WithCancel(context.Background())
		e := &entry{id: d.revision, ctx: ctx, cancel: cancel}
		*slot = e
		go d.begin(e, req)
		return
	}
	if old == nil || req.ID != old.id {
		out.Error = "连接已改变，请确认当前连接。"
		return
	}
	switch req.Action {
	case "stop":
		old.close()
		*slot = nil
	case "approve":
		if req.Side != "host" || old.session == nil {
			out.Error = "请先核对两端校验码。"
			return
		}
		if err := old.session.approve(req.Code); err != nil {
			out.Error = err.Error()
		}
	default:
		out.Error = "不支持的操作。"
	}
	return
}

func (d *desktop) begin(e *entry, req request) {
	err := d.connect(e, req)
	if err != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		if e.ctx.Err() == nil {
			e.failure = err.Error()
			e.close()
		}
	}
}
func (d *desktop) connect(e *entry, req request) error {
	host := req.Side == "host"
	var t target
	var inv signal
	var err error
	if host {
		if !req.Demo {
			t, err = selectTarget(req.IP, req.Port, bindings())
			if err != nil {
				return err
			}
		}
	} else {
		id, _, err := parseDiscoveryInvite(req.Code)
		if err != nil {
			return err
		}
		offer, err := fetchDiscoveryOffer(e.ctx, id)
		if err != nil {
			return err
		}
		inv, err = decode(offer, webrtc.SDPTypeOffer)
		if err != nil {
			return err
		}
		if inv.ID != id {
			return invalidCode
		}
		if inv.Remote && !req.Outside {
			return errors.New("对方启用了跨网络连接。请打开「跨网络连接」后重试。")
		}
		req.Outside = inv.Remote
	}
	if e.ctx.Err() != nil {
		return context.Canceled
	}
	s, err := makeSession(host, t, req.Outside, d.loopback, true)
	if err != nil {
		return err
	}
	d.mu.Lock()
	if e.ctx.Err() != nil {
		d.mu.Unlock()
		s.stop("已取消")
		return context.Canceled
	}
	e.session = s
	d.mu.Unlock()
	if host {
		return s.offer()
	}
	return s.answer(inv)
}
