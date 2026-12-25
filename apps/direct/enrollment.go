package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/nacl/box"
	d "linkx.local/cloud/directory"
)

// A local receipt is required on *both* devices. A directory record alone
// can never add a peer, even if it comes back after a local removal.
type consent struct {
	Signature, Secret, Message string
	Sender                     bool
}
type enrollment struct {
	Seed, BoxPublic, BoxPrivate string
	Sequence                    uint64
	Consents                    map[string]consent
}
type requestView struct {
	ID       string `json:"id"`
	Number   string `json:"number"`
	Name     string `json:"name"`
	Message  string `json:"message"`
	Created  int64  `json:"created"`
	Outgoing bool   `json:"outgoing"`
	Invalid  bool   `json:"invalid,omitempty"`
}
type mailbox struct {
	mu      sync.Mutex // serializes the directory only, never held by the data plane
	url     string
	views   []requestView
	items   map[string]d.Item
	blocked []string
	note    string
}
type sealedRequest struct{ Secret, Message, ID, From, To string }

var unavailable = errors.New("暂时无法同步设备申请，请检查网络后重试")
var invalidRequest = errors.New("申请已变更或身份无效，请刷新后重试")

func (m *manager) identity() (d.Card, ed25519.PrivateKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return d.Card{}, nil, errors.New("客户端已退出")
	}
	e := m.cfg.Directory
	if e.Seed == "" && m.cfg.Self.Number == "" {
		pub, priv, err := box.GenerateKey(rand.Reader)
		if err != nil {
			return d.Card{}, nil, err
		}
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return d.Card{}, nil, err
		}
		e.Seed = d.Encode(key.Seed())
		e.BoxPublic = d.Encode(pub[:])
		e.BoxPrivate = d.Encode(priv[:])
		m.cfg.Directory = e
		if m.save() != nil {
			m.cfg.Directory = enrollment{}
			return d.Card{}, nil, errors.New("无法保存本机身份")
		}
	}
	seed := d.Decode(e.Seed, 32)
	if seed == nil || d.Decode(e.BoxPrivate, 32) == nil || d.Decode(e.BoxPublic, 32) == nil {
		return d.Card{}, nil, errors.New("本机配对身份无法读取")
	}
	key := ed25519.NewKeyFromSeed(seed)
	self := m.cfg.Self
	return d.Card{ID: self.ID, Number: self.Number, Name: self.Name, Verify: d.Encode(key.Public().(ed25519.PublicKey)), Box: e.BoxPublic}, key, nil
}

// Persist the sequence and consent before the network write. A lost HTTP
// response is recovered by the next signed sync, including after a restart.
func (m *manager) post(q d.Command, c *consent) (d.Response, error) {
	var v d.Response
	self, key, err := m.identity()
	if err != nil {
		return v, err
	}
	q.Self = self
	q.At = time.Now().Unix()
	if q.Action != "sync" && q.Action != "lookup" {
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return v, unavailable
		}
		old := m.cfg.Directory
		m.cfg.Directory.Sequence++
		q.Seq = m.cfg.Directory.Sequence
		q.Sign(key)
		if c != nil {
			if c.Sender {
				c.Signature = q.Signature
			}
			receipts := maps.Clone(old.Consents)
			if receipts == nil {
				receipts = map[string]consent{}
			}
			receipts[q.ID] = *c
			m.cfg.Directory.Consents = receipts
		}
		if m.save() != nil {
			m.cfg.Directory = old
			m.mu.Unlock()
			return v, errors.New("无法保存本机申请记录")
		}
		m.mu.Unlock()
	} else {
		q.Sign(key)
	}
	body, _ := json.Marshal(q)
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Post(m.mail.url, "application/json", bytes.NewReader(body))
	if err != nil {
		return v, unavailable
	}
	defer res.Body.Close()
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v) != nil {
		return v, unavailable
	}
	if res.StatusCode == 409 && d.ValidText(v.Error, 100) && v.Error != "" {
		return v, errors.New(v.Error)
	}
	if res.StatusCode != 200 || !d.ValidNumber(v.Number) || self.Number != "" && v.Number != self.Number {
		return v, unavailable
	}
	return v, nil
}
func (m *manager) openRequest(o d.Command, self d.Card) (sealedRequest, bool) {
	var msg sealedRequest
	if o.Binding != self.Binding() || o.Target != self.Number || o.Self.Number == self.Number || !d.ValidNumber(o.Self.Number) || o.Self.ID == self.ID || !validName(o.Self.Name) || o.Action != "send" || !validKey(o.ID) || !o.Valid() {
		return msg, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(o.Sealed)
	if err != nil || len(raw) > 768 {
		return msg, false
	}
	pub := (*[32]byte)(d.Decode(self.Box, 32))
	priv := (*[32]byte)(d.Decode(m.cfg.Directory.BoxPrivate, 32))
	plain, ok := box.OpenAnonymous(nil, raw, pub, priv)
	if !ok || json.Unmarshal(plain, &msg) != nil || msg.ID != o.ID || msg.From != o.Self.Binding() || msg.To != self.Binding() || !validKey(msg.Secret) || !d.ValidText(msg.Message, 50) {
		return sealedRequest{}, false
	}
	return msg, true
}
func (m *manager) sendRequest(q input, self d.Card) error {
	num := strings.Join(strings.Fields(q.ID), "")
	if !d.ValidNumber(num) || num == self.Number {
		return errors.New("请输入另一台设备的 9 位 ID")
	}
	if !d.ValidText(q.Message, 50) {
		return errors.New("验证消息最多 50 个字，请勿输入控制字符")
	}
	v, err := m.post(d.Command{Action: "lookup", Target: num}, nil)
	if err != nil {
		return err
	}
	other := v.Found
	if other == nil || other.Number != num || d.Decode(other.ID, 24) == nil || d.Decode(other.Verify, 32) == nil || d.Decode(other.Box, 32) == nil {
		return invalidRequest
	}
	m.mu.Lock()
	duplicate := m.peer(other.ID) >= 0
	full := len(m.cfg.Peers)+len(m.cfg.Directory.Consents) >= maxPeers
	m.mu.Unlock()
	if duplicate {
		return errors.New("这台设备已配对")
	}
	if full {
		return errors.New("已达到设备或申请数量上限")
	}
	id, err := randomID()
	if err != nil {
		return err
	}
	secret, err := randomID()
	if err != nil {
		return err
	}
	note := strings.TrimSpace(q.Message)
	msg, _ := json.Marshal(sealedRequest{Secret: secret, Message: note, ID: id, From: self.Binding(), To: other.Binding()})
	sealed, err := box.SealAnonymous(nil, msg, (*[32]byte)(d.Decode(other.Box, 32)), rand.Reader)
	if err != nil {
		return invalidRequest
	}
	_, err = m.post(d.Command{Action: "send", Target: num, ID: id, Binding: other.Binding(), Sealed: d.Encode(sealed)}, &consent{Secret: secret, Message: note, Sender: true})
	return err
}
func (m *manager) changeRequest(q input, self d.Card) error {
	if q.Action == "request" {
		return m.sendRequest(q, self)
	}
	if q.Action == "unblock" {
		_, err := m.post(d.Command{Action: q.Action, Target: q.ID}, nil)
		return err
	}
	m.mu.Lock()
	it, ok := m.mail.items[q.ID]
	o := it.Offer
	if !ok || it.Status != "pending" || (q.Action == "withdraw") != (o.Self.Number == self.Number) {
		m.mu.Unlock()
		return invalidRequest
	}
	var c *consent
	if q.Action == "approve" {
		msg, valid := m.openRequest(o, self)
		if !valid || m.peer(o.Self.ID) >= 0 {
			m.mu.Unlock()
			return invalidRequest
		}
		if len(m.cfg.Peers)+len(m.cfg.Directory.Consents) >= maxPeers {
			m.mu.Unlock()
			return errors.New("已达到设备或申请数量上限")
		}
		c = &consent{Secret: msg.Secret, Signature: o.Signature}
	}
	m.mu.Unlock()
	_, err := m.post(d.Command{Action: q.Action, ID: q.ID, Binding: o.Signature}, c)
	return err
}

func (m *manager) enroll(q input) error {
	m.mail.mu.Lock()
	defer m.mail.mu.Unlock()
	self, _, err := m.identity()
	if err != nil {
		return err
	}
	if self.Number == "" {
		v, e := m.post(d.Command{Action: "sync"}, nil)
		if e != nil {
			return e
		}
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return unavailable
		}
		m.cfg.Self.Number = v.Number
		if m.save() != nil {
			m.cfg.Self.Number = ""
			m.mu.Unlock()
			return errors.New("无法保存设备 ID")
		}
		m.mu.Unlock()
		self.Number = v.Number
	}
	var actionErr error
	if q.Action != "syncdevices" {
		actionErr = m.changeRequest(q, self)
	}
	v, err := m.post(d.Command{Action: "sync"}, nil)
	if err == nil {
		var ack []string
		ack, err = m.consume(self, v)
		if err == nil && len(ack) > 0 {
			_, _ = m.post(d.Command{Action: "ack", Ack: ack}, nil)
		}
	}
	m.mu.Lock()
	m.mail.note = ""
	if err != nil {
		m.mail.note = err.Error()
	}
	m.mu.Unlock()
	if actionErr != nil {
		return actionErr
	}
	if err != nil && q.Action != "syncdevices" {
		return errors.New("操作已提交，等待同步结果")
	}
	return err
}

func (m *manager) consume(self d.Card, v d.Response) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, unavailable
	}
	old := m.cfg
	receipts := map[string]consent{}
	var added []trust
	var ack []string
	var views []requestView
	items := map[string]d.Item{}
	var events []string
	for _, it := range v.Items {
		o := it.Offer
		outgoing := o.Self.Number == self.Number
		c, consented := old.Directory.Consents[o.ID]
		if outgoing && (!consented || !c.Sender) {
			if it.Status != "pending" {
				ack = append(ack, o.ID)
			}
			continue
		}
		if it.Status == "pending" {
			row := requestView{ID: o.ID, Number: o.Target, Outgoing: outgoing, Created: it.Created, Message: c.Message}
			if outgoing {
				if o.Signature != c.Signature || !o.Valid() || o.Self.Binding() != self.Binding() {
					return nil, invalidRequest
				}
				receipts[o.ID] = c
			} else {
				msg, ok := m.openRequest(o, self)
				row.Invalid = !ok || m.peer(o.Self.ID) >= 0
				row.Name = o.Self.Name
				row.Number = o.Self.Number
				row.Message = msg.Message
			}
			items[o.ID] = it
			views = append(views, row)
			continue
		}
		if it.Status == "accepted" && consented {
			a := it.Approval
			if a == nil || a.Action != "approve" || a.ID != o.ID || a.Binding != o.Signature || a.Self.Number != o.Target || !validName(a.Self.Name) || !a.Valid() || a.Self.Binding() != o.Binding || !o.Valid() || o.Signature != c.Signature || outgoing != c.Sender || !validKey(c.Secret) {
				return nil, invalidRequest
			}
			peer := o.Self
			if outgoing {
				if o.Self.Binding() != self.Binding() {
					return nil, invalidRequest
				}
				peer = a.Self
			} else if a.Self.Binding() != self.Binding() {
				return nil, invalidRequest
			}
			if peer.ID == self.ID || !d.ValidNumber(peer.Number) {
				return nil, invalidRequest
			}
			if m.peer(peer.ID) < 0 && !slices.ContainsFunc(added, func(t trust) bool { return t.ID == peer.ID }) {
				if len(old.Peers)+len(added) >= maxPeers {
					return nil, errors.New("设备列表已满，请移除闲置设备")
				}
				added = append(added, trust{device: device{ID: peer.ID, Name: peer.Name, Number: peer.Number}, Host: outgoing, Secret: c.Secret})
			}
		} else if outgoing && it.Status == "declined" {
			events = append(events, o.Target+" 已拒绝连接申请")
		} else if outgoing && it.Status == "expired" {
			events = append(events, o.Target+" 的连接申请已过期")
		}
		ack = append(ack, o.ID)
	}
	if len(added) > 0 || !maps.Equal(old.Directory.Consents, receipts) {
		m.cfg.Directory.Consents = receipts
		m.cfg.Peers = append(slices.Clone(old.Peers), added...)
		if m.save() != nil {
			m.cfg = old
			return nil, errors.New("无法保存配对，请稍后重试")
		}
	}
	m.mail.views = views
	m.mail.items = items
	m.mail.blocked = v.Blocked
	for _, p := range added {
		m.log(p.Name, "已配对")
		m.start(p)
	}
	for _, event := range events {
		m.log("设备申请", event)
	}
	return ack, nil
}
func (m *manager) watchRequests() {
	for {
		err := m.enroll(input{Action: "syncdevices"})
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return
		}
		if err != nil {
			m.mail.note = err.Error()
		}
		m.mu.Unlock()
		time.Sleep(10 * time.Second)
	}
}
