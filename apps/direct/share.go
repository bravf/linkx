package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Store one editable rule. Each concrete grant has its own id and lifetime.
func (r rule) parts() []service {
	if r.Website != nil {
		if r.Protocol != "" || r.Ping || len(r.Ports) != 0 {
			return nil
		}
		return r.websiteParts()
	}
	ports := r.Ports
	if len(ports) == 0 {
		ports = []int{r.Port}
	} else if ports[0] != r.Port || r.Port == 0 {
		return nil
	}
	var out []service
	for _, p := range ports {
		for _, proto := range []string{"", "udp", "ping"} {
			if proto == "" && r.Protocol == "udp" || proto == "udp" && r.Protocol == "" || proto == "ping" && !r.Ping {
				continue
			}
			if r.Protocol != "" && r.Protocol != "udp" && r.Protocol != "both" {
				return nil
			}
			s := r.service
			s.Port = p
			s.Protocol = proto
			if !s.valid() {
				return nil
			}
			if p != r.Port || proto != "" {
				h := sha256.Sum256([]byte(fmt.Sprintf("linkx/packet/%s/%s/%d", r.ID, proto, p)))
				s.ID = base64.RawURLEncoding.EncodeToString(h[:24])
			}
			out = append(out, s)
		}
	}
	return out
}
func (m *manager) shareStamp() string {
	data, _ := json.Marshal(m.cfg.Rules)
	h := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(h[:16])
}
func (m *manager) changeRules(q input) error {
	stale := errors.New("共享已变更，请重新打开后核对")
	if q.Action != "save" && q.Stamp != m.shareStamp() {
		return stale
	}
	if q.Action == "permissions" {
		if m.peer(q.ID) < 0 {
			return stale
		}
		selected := map[string]bool{}
		for _, id := range q.Selection {
			selected[id] = true
		}
		for i, r := range m.cfg.Rules {
			want := selected[r.ID]
			delete(selected, r.ID)
			if want == slices.Contains(r.Peers, q.ID) {
				continue
			}
			if want {
				if len(r.Peers) == 0 {
					return errors.New("请先编辑草稿，确认共享范围和网络")
				}
				r.Peers = append(slices.Clone(r.Peers), q.ID)
			} else {
				r.Peers = slices.DeleteFunc(slices.Clone(r.Peers), func(id string) bool { return id == q.ID })
				if len(r.Peers) == 0 {
					r.Enabled = false
				}
			}
			m.cfg.Rules[i] = r
		}
		if len(selected) > 0 {
			return stale
		}
		return nil
	}
	items := q.Items
	if q.Action == "save" {
		items = []input{q}
	}
	if len(items) == 0 || len(items) > maxRules {
		return errors.New("一次请添加 1 到 48 项共享")
	}
	for i, item := range items {
		if len(items) > 1 && item.ID != "" {
			return stale
		}
		if err := m.saveRule(item); err != nil {
			if len(items) > 1 {
				return fmt.Errorf("第 %d 项未保存 · %w", i+1, err)
			}
			return err
		}
	}
	return nil
}
func (m *manager) saveRule(q input) error {
	j := slices.IndexFunc(m.cfg.Rules, func(r rule) bool { return r.ID == q.ID })
	if q.ID != "" && j < 0 {
		return errors.New("共享已删除")
	}
	q.Name = strings.TrimSpace(q.Name)
	if !validName(q.Name) {
		return errors.New("请填写 1 到 48 个字符的名称")
	}
	if len(q.Peers) > maxPeers || (len(q.Peers) == 0) != q.Draft {
		return errors.New("请选择允许访问的设备")
	}
	for i, id := range q.Peers {
		if m.peer(id) < 0 || slices.Contains(q.Peers[:i], id) {
			return errors.New("授权设备已变更")
		}
	}
	if q.Protocol != "" && q.Protocol != "udp" && q.Protocol != "both" || q.Kind == "website" && q.Protocol != "" || q.Ping && (q.Kind != "host" && q.Kind != "subnet") {
		return errors.New("此共享范围不支持所选协议")
	}
	if len(q.Ports) > maxRules || len(q.Ports) > 0 && (q.Port < 1 || q.Ports[0] != q.Port) {
		return errors.New("请核对端口列表")
	}
	for i, p := range q.Ports {
		if p < 1 || p > 65535 || slices.Contains(q.Ports[:i], p) {
			return errors.New("端口无效或重复")
		}
	}
	r, err := ruleFor(q)
	if err != nil {
		return err
	}
	r.Protocol, r.Ports, r.Ping = q.Protocol, slices.Clone(q.Ports), q.Ping
	if j < 0 {
		r.ID, err = randomID()
		if err != nil {
			return err
		}
	} else if len(m.cfg.Rules[j].Peers) > 0 && !m.cfg.Rules[j].Enabled {
		r.Enabled = false
	}
	count := len(r.parts())
	if count == 0 {
		return errors.New("地址与协议不匹配，本机回环地址及网站只支持 TCP")
	}
	for k, old := range m.cfg.Rules {
		if k != j {
			count += max(1, len(old.parts()))
		}
	}
	if count > maxRules {
		return errors.New("最多 48 项地址、端口和协议组合，请缩小范围")
	}
	if j < 0 {
		m.cfg.Rules = append(m.cfg.Rules, r)
	} else {
		m.cfg.Rules[j] = r
	}
	return nil
}

// Probe only saved, already authorized TCP endpoints. Keep slow network I/O
// outside the state lock and never probe an entire host or subnet.
func (m *manager) probeGrant(id string) string {
	m.mu.Lock()
	i := slices.IndexFunc(m.cfg.Rules, func(r rule) bool { return r.ID == id })
	if i < 0 {
		m.mu.Unlock()
		return "共享已变更"
	}
	r := m.cfg.Rules[i]
	t, ok := m.target(r, m.snapshot())
	m.mu.Unlock()
	if !ok || r.Port == 0 || r.wildcard() || !r.Enabled || len(r.Peers) == 0 {
		return "请确认网络并启用共享"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var results []string
	for _, s := range r.parts() {
		if s.Protocol != "" {
			continue
		}
		g := grant{svc: s, t: t, ctx: ctx}
		name := ""
		if s.Dynamic {
			name = s.Domain
		}
		target, err := g.resolve(name, false)
		label := fmt.Sprintf("%d 未接通", s.Port)
		if err == nil {
			if c, e := target.dial(ctx); e == nil {
				c.Close()
				label = fmt.Sprintf("%d 可连接", s.Port)
			}
		}
		results = append(results, label)
		if ctx.Err() != nil {
			results = append(results, "检测超时")
			break
		}
	}
	return "TCP · " + strings.Join(results, " / ")
}
