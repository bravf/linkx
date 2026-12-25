package main

import (
	"encoding/json"
	d "linkx.local/cloud/directory"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineApplications(t *testing.T) {
	testDiscovery(t)
	root := t.TempDir()
	path := filepath.Join(root, "cloud.json")
	var server *httptest.Server
	restart := func() {
		if server != nil {
			server.Close()
		}
		db, e := d.New(path)
		if e != nil {
			t.Fatal(e)
		}
		server = httptest.NewServer(db)
	}
	restart()
	defer func() { server.Close() }()
	open := func(name string) *manager {
		m, e := loadManager(filepath.Join(root, name), true)
		if e != nil {
			t.Fatal(e)
		}
		m.mail.url = server.URL
		t.Cleanup(func() { m.dispatch(input{Action: "shutdown"}) })
		return m
	}
	act := func(m *manager, action, id, note string) overview {
		t.Helper()
		v := m.dispatch(input{Action: action, ID: id, Message: note, Name: note})
		if v.Error != "" {
			t.Fatalf("%s: %s", action, v.Error)
		}
		return v
	}
	sync := func(m *manager) overview { return act(m, "syncdevices", "", "") }
	stop := func(m *manager) { act(m, "shutdown", "", "") }
	a := open("a")
	target := sync(a).Self
	if !d.ValidNumber(target.Number) {
		t.Fatal("no stable number")
	}
	// Simulate an existing installation with an offline peer and a grant.
	oldID, _ := randomID()
	oldKey, _ := randomID()
	a.mu.Lock()
	a.cfg.Peers = []trust{{device: device{ID: oldID, Name: "已备注", Paused: true}, Secret: oldKey}}
	a.cfg.Rules = []rule{{service: service{ID: "old"}, Peers: []string{oldID}, Enabled: true}}
	if e := a.save(); e != nil {
		t.Fatal(e)
	}
	a.mu.Unlock()
	stop(a)
	b := open("b")
	if b.dispatch(input{Action: "request", ID: target.Number, Message: strings.Repeat("字", 51)}).Error == "" {
		t.Fatal("accepted long message")
	}
	note := strings.Repeat("家", 49) + "🏠"
	sent := act(b, "request", target.Number, note)
	if len(sent.Requests) != 1 || !sent.Requests[0].Outgoing || len(sent.Peers) != 0 {
		t.Fatal("request gave access")
	}
	id := sent.Requests[0].ID
	if b.dispatch(input{Action: "request", ID: target.Number}).Error == "" {
		t.Fatal("duplicate request")
	}
	if b.dispatch(input{Action: "approve", ID: id}).Error == "" {
		t.Fatal("self approval")
	}
	secret := b.cfg.Directory.Consents[id].Secret
	raw, _ := os.ReadFile(path)
	view, _ := json.Marshal(sent)
	for _, s := range []string{secret, b.cfg.Directory.Seed, b.cfg.Directory.BoxPrivate} {
		if s == "" || strings.Contains(string(raw), s) || strings.Contains(string(view), s) {
			t.Fatal("private material exposed")
		}
	}
	if strings.Contains(string(raw), note) {
		t.Fatal("plaintext note in cloud")
	}
	stop(b)
	c := open("c")
	act(c, "request", target.Number, "")
	stop(c)
	restart()
	a = open("a")
	v := sync(a)
	if v.Self.Number != target.Number || len(v.Requests) != 2 || len(v.Peers) != 1 || len(v.Rules) != 1 {
		t.Fatal("lost state on restart")
	}
	for _, r := range v.Requests {
		if r.ID == id {
			if r.Invalid || r.Message != note || r.Number != sent.Self.Number {
				t.Fatal("wrong sender")
			}
		} else {
			act(a, "decline", r.ID, "")
		}
	}
	v = act(a, "approve", id, "")
	if len(v.Peers) != 2 || len(v.Requests) != 0 || v.Peers[1].ID != sent.Self.ID || v.Peers[0].Name != "已备注" || len(v.Rules[0].Peers) != 1 || v.Rules[0].Peers[0] != oldID {
		t.Fatal("approval altered existing grants")
	}
	if a.cfg.Peers[1].Secret != secret || a.cfg.Peers[1].Host {
		t.Fatal("recipient trust mismatch")
	}
	act(a, "rename", v.Peers[1].ID, "本地备注")
	stop(a)
	restart()
	b = open("b")
	v = sync(b)
	if len(v.Peers) != 1 || v.Peers[0].Name == "本地备注" || b.cfg.Peers[0].Secret != secret || !b.cfg.Peers[0].Host || len(v.Rules) != 0 {
		t.Fatal("offline receipt mismatch")
	}
	act(b, "forget", target.ID, "")
	if len(sync(b).Peers) != 0 {
		t.Fatal("removed device returned")
	}
	stop(b)
	c = open("c")
	v = sync(c)
	if len(v.Requests) != 0 || len(v.Peers) != 0 || len(v.Logs) == 0 {
		t.Fatal("declined request still active")
	}
	stop(c)
	a = open("a")
	v = sync(a)
	if len(v.Peers) != 2 || v.Peers[1].Name != "本地备注" {
		t.Fatal("local name not persisted")
	}
	stop(a)
}
func TestWithdrawAndBlock(t *testing.T) {
	store, _ := d.New("")
	srv := httptest.NewServer(store)
	defer srv.Close()
	init := func() *manager {
		m, e := loadManager(filepath.Join(t.TempDir(), "device"), true)
		if e != nil {
			t.Fatal(e)
		}
		m.mail.url = srv.URL
		t.Cleanup(func() { m.dispatch(input{Action: "shutdown"}) })
		return m
	}
	a, b := init(), init()
	act := func(m *manager, action, id string) overview {
		t.Helper()
		v := m.dispatch(input{Action: action, ID: id})
		if v.Error != "" {
			t.Fatal(v.Error)
		}
		return v
	}
	target := act(a, "syncdevices", "").Self.Number
	v := act(b, "request", target)
	id := v.Requests[0].ID
	act(a, "syncdevices", "")
	act(b, "withdraw", id)
	if a.dispatch(input{Action: "approve", ID: id}).Error == "" || len(a.cfg.Peers) > 0 {
		t.Fatal("stale approval succeeded")
	}
	v = act(b, "request", target)
	act(a, "syncdevices", "")
	blocked := act(a, "block", v.Requests[0].ID)
	if len(blocked.Blocked) != 1 || b.dispatch(input{Action: "request", ID: target}).Error == "" {
		t.Fatal("blocking failed")
	}
	act(a, "unblock", v.Self.Number)
	act(b, "request", target)
	if len(act(a, "syncdevices", "").Requests) != 1 {
		t.Fatal("unblock failed")
	}
}

// The approval reached the server, but the recipient shut down before it
// could read the response. Neither losing the reply nor redelivery may
// require a second approval or restore a subsequently removed device.
func TestApprovalDeliveryAfterRestart(t *testing.T) {
	testDiscovery(t)
	store, err := d.New(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(store)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "recipient")
	client := func(path string) *manager {
		m, e := loadManager(path, true)
		if e != nil {
			t.Fatal(e)
		}
		m.mail.url = srv.URL
		t.Cleanup(func() { m.dispatch(input{Action: "shutdown"}) })
		return m
	}
	sync := func(m *manager) overview {
		v := m.dispatch(input{Action: "syncdevices"})
		if v.Error != "" {
			t.Fatal(v.Error)
		}
		return v
	}
	a := client(path)
	b := client(filepath.Join(t.TempDir(), "sender"))
	target := sync(a).Self.Number
	v := b.dispatch(input{Action: "request", ID: target})
	if v.Error != "" {
		t.Fatal(v.Error)
	}
	id := sync(a).Requests[0].ID
	self, _, _ := a.identity()
	if err := a.changeRequest(input{Action: "approve", ID: id}, self); err != nil {
		t.Fatal(err)
	}
	a.dispatch(input{Action: "shutdown"})
	a = client(path)
	self, _, _ = a.identity()
	receipt, err := a.post(d.Command{Action: "sync"}, nil)
	if err != nil || len(receipt.Items) != 1 {
		t.Fatal("approval missing")
	}
	original := *receipt.Items[0].Approval
	receipt.Items[0].Approval.Self.Name = "篡改的设备名"
	if _, err = a.consume(self, receipt); err == nil || len(a.cfg.Peers) > 0 {
		t.Fatal("invalid receipt accepted")
	}
	receipt.Items[0].Approval = &original
	if _, err = a.consume(self, receipt); err != nil || len(a.cfg.Peers) != 1 {
		t.Fatal("approval failed")
	}
	a.dispatch(input{Action: "forget", ID: v.Self.ID})
	if len(sync(a).Peers) > 0 {
		t.Fatal("redelivery restored removed peer")
	}
	if len(sync(b).Peers) != 1 {
		t.Fatal("sender lost approval")
	}
}
