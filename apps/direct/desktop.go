package main

import (
	"encoding/json"
	"errors"
	"linkx.local/cloud/fair"
	"linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/netipc"

	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const maxPeers = 100
const maxRules = 48

type device struct {
	Number   string `json:"number,omitempty"`
	NoAccess bool   `json:"noAccess"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Paused   bool   `json:"paused"`
}
type trust struct {
	device
	Secret string
	Host   bool
}
type service struct {
	Generation uint64 `json:"generation,omitempty"`
	// Presentation metadata on the wire only. ID remains the individual grant.
	Group    string `json:"group,omitempty"`
	Site     bool   `json:"site,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Dynamic  bool   `json:"dynamic,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Endpoint bool   `json:"endpoint,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Port     int    `json:"port"`
}
type rule struct {
	Ports   []int           `json:"ports,omitempty"`
	Ping    bool            `json:"ping,omitempty"`
	Website *websiteOptions `json:"website,omitempty"`
	service
	Peers   []string `json:"peers"`
	Enabled bool     `json:"enabled"`
	Network string   `json:"network"`
	Index   int      `json:"index"`
}
type record struct {
	Recent string `json:"recent,omitempty"`
	At     int64  `json:"at"`
	Device string `json:"device"`
	Event  string `json:"event"`
}
type config struct {
	Directory enrollment
	RemoteOff bool `json:"remoteOff,omitempty"`
	LocalRank int  `json:"localRank,omitempty"`
	Self      device
	Peers     []trust
	Rules     []rule
}
type input struct {
	Items     []input         `json:"items,omitempty"`
	Protocol  string          `json:"protocol,omitempty"`
	Ports     []int           `json:"ports,omitempty"`
	Ping      bool            `json:"ping,omitempty"`
	Selection []string        `json:"selection,omitempty"`
	Stamp     string          `json:"stamp,omitempty"`
	Website   *websiteOptions `json:"website,omitempty"`
	Domain    string          `json:"domain,omitempty"`
	Kind      string          `json:"kind"`
	Draft     bool            `json:"draft"`
	Action    string          `json:"action"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Message   string          `json:"message"`
	IP        string          `json:"ip"`
	Port      int             `json:"port"`
	Enabled   bool            `json:"enabled"`
	Peers     []string        `json:"peers"`
	Peer      string          `json:"peer"`
}
type resource struct {
	IssueKind  string `json:"issueKind,omitempty"`
	Source     string `json:"source,omitempty"`
	Issue      string `json:"issue,omitempty"`
	Original   string `json:"original,omitempty"`
	OriginalIP string `json:"originalIP,omitempty"`
	Entry      int    `json:"entry,omitempty"`
	Health     string `json:"health,omitempty"`
	Checked    int64  `json:"checked,omitempty"`
	service
	Route string `json:"route"`
}
type peerView struct {
	Sharing usageView `json:"sharing"`

	UploadRate   int64       `json:"uploadRate"`
	DownloadRate int64       `json:"downloadRate"`
	Saved        int64       `json:"saved"`
	Assets       bool        `json:"assets"`
	LocalReport  *pathReport `json:"localReport,omitempty"`
	RemoteReport *pathReport `json:"remoteReport,omitempty"`

	Version string `json:"version,omitempty"`

	PathFailure string `json:"pathFailure,omitempty"`
	Control     string `json:"control,omitempty"`
	Transport   string `json:"transport,omitempty"`

	device
	Status   string     `json:"status"`
	Note     string     `json:"note"`
	Services []resource `json:"services"`
	Sent     int64      `json:"sent"`
	Received int64      `json:"received"`
	Latency  int64      `json:"latency"`
}
type ruleView struct {
	rule
	Available bool `json:"available"`
}
type overview struct {
	Stamp          string        `json:"stamp"`
	LocalRank      int           `json:"localRank"`
	Access         accessView    `json:"access"`
	Revision       uint64        `json:"revision"`
	Self           device        `json:"self"`
	Peers          []peerView    `json:"peers"`
	Rules          []ruleView    `json:"rules"`
	Logs           []record      `json:"logs"`
	Requests       []requestView `json:"requests"`
	Blocked        []string      `json:"blocked"`
	DirectoryError string        `json:"directoryError,omitempty"`
	Error          string        `json:"error,omitempty"`
}
type manager struct {
	flows                chan struct{}
	upload               *fair.Queue
	api                  string
	bus                  *deviceBus
	joinSlots, hostSlots chan struct{}
	engine               easytier.Factory
	managing             bool
	componentError       string
	launch               func(string, []string) error // Only desktop sessions can request system access.

	network     *network
	netNote     string
	mu          sync.Mutex
	path        string
	cfg         config
	links       map[string]*link
	mail        mailbox
	logs        []record
	eventWriter *eventJournal
	revision    uint64
	stopped     bool
	loopback    bool
	loopbackUDP target // in-memory integration fixture, never loaded from configuration
	lock        *os.File
}

func loadManager(path string, loopback bool) (*manager, error) {
	return loadManagerWithEngine(path, loopback, nil)
}
func loadManagerWithEngine(path string, loopback bool, engine easytier.Factory) (*manager, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := lockSettings(path + ".lock")
	if err != nil {
		return nil, errors.New("LinkX 已在运行或无法锁定配置，请从托盘打开已有窗口")
	}
	// Bound simultaneous native cold starts, independently of active users or
	// streams. Larger bursts can starve relay handshakes during mixed fan-in.
	m := &manager{api: discoveryAPI, joinSlots: make(chan struct{}, 4), hostSlots: make(chan struct{}, 4), engine: engine, path: path, links: map[string]*link{}, loopback: loopback, lock: f}
	if !loopback {
		m.engine = easytier.Bundled()
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		m.cfg.Self.ID, err = randomID()
		m.cfg.Self.Name, _ = os.Hostname()
		if !validName(m.cfg.Self.Name) {
			m.cfg.Self.Name = "我的电脑"
		}
		if err == nil {
			err = m.save()
		}
	} else if err == nil {
		err = json.Unmarshal(data, &m.cfg)
	}
	if err != nil || !validKey(m.cfg.Self.ID) {
		f.Close()
		return nil, errors.New("设备配置无法读取，已停止联网。请检查本机 LinkX 配置")
	}
	if data, e := os.ReadFile(path + ".events"); e == nil {
		_ = json.Unmarshal(data, &m.logs)
	}
	if m.cfg.LocalRank < 0 || m.cfg.LocalRank > len(m.cfg.Peers) {
		m.cfg.LocalRank = 0
	}
	m.eventWriter = newJournal(path + ".events")
	m.upgradeBindings()
	m.mu.Lock()
	for _, p := range m.cfg.Peers {
		if !p.Paused && validKey(p.Secret) {
			m.start(p)
		}
	}
	m.mu.Unlock()

	go m.watchNetworks()
	return m, nil
}
func writePrivate(path string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".linkx-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func (m *manager) save() error { return writePrivate(m.path, m.cfg) }
func (m *manager) log(who, event string) {
	m.appendRecord(record{At: time.Now().Unix(), Device: who, Event: event})
}
func (m *manager) appendRecord(r record) {
	m.logs = append([]record{r}, m.logs...)
	if len(m.logs) > 200 {
		m.logs = m.logs[:200]
	}
	if m.eventWriter != nil && !m.stopped {
		m.eventWriter.offer(m.logs)
	}
}
func (m *manager) peer(id string) int {
	return slices.IndexFunc(m.cfg.Peers, func(p trust) bool { return p.ID == id })
}

// Take one consistent snapshot for a whole grant refresh, even with many peers.
type grantSnapshot struct {
	nets     []binding
	direct   []binding
	stamp    string
	selected map[service]target
}

func (m *manager) snapshot() grantSnapshot {
	var snap grantSnapshot
	if m.loopback || len(m.cfg.Rules) == 0 {
		return snap
	}
	snap.nets = currentBindings()
	snap.stamp = networkStamp(snap.nets)
	snap.selected = make(map[service]target)
	for _, r := range m.cfg.Rules {
		if strings.HasPrefix(r.Network, "route1:") {
			if t, err := bindDestination(r.service, snap.nets); err == nil {
				snap.selected[r.service] = t
			}
		}
	}
	if slices.ContainsFunc(m.cfg.Rules, func(r rule) bool {
		return !r.Dynamic && r.Network != "" && !strings.HasPrefix(r.Network, "v4-") && !strings.HasPrefix(r.Network, "route1:")
	}) {
		snap.direct = bindings()
	}
	return snap
}
func (m *manager) syncAll() {
	snap := m.snapshot()
	for _, l := range m.links {
		l.syncGrants(snap)
	}
}
func (m *manager) target(r rule, snap grantSnapshot) (target, bool) {
	if m.loopback {
		if r.Protocol == "udp" {
			return m.loopbackUDP, true
		}
		return target{}, true
	}
	if r.Website != nil {
		return target{stamp: websiteGrant, follow: r.Website.System}, r.Network == websiteGrant && r.validWebsite()
	}
	if r.Dynamic {
		return target{stamp: dnsGrant}, r.Network == dnsGrant && r.valid()
	}
	if strings.HasPrefix(r.Network, "route1:") {
		t, ok := snap.selected[r.service]
		return t, ok && t.stamp == r.Network
	}
	sc, ok := r.service.scope()
	if !ok {
		return target{}, false
	}
	if strings.HasPrefix(r.Network, "v4-") {
		return target{stamp: r.Network}, snap.stamp == r.Network && (sc.Prefix.Bits() < 32 || usableHost(sc.Prefix.Addr(), snap.nets))
	}
	if r.Port == 0 {
		return target{}, false
	}
	t, e := selectTarget(r.IP, r.Port, snap.direct)
	return t, e == nil && t.source.String() == r.Network && t.iface == r.Index
}
func (m *manager) watchNetworks() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	previous := currentBindings()
	last := time.Now()
	for range tick.C {
		now := time.Now()
		current := currentBindings()
		changed := !slices.Equal(previous, current) || now.UnixMilli()-last.UnixMilli() > 8000
		previous, last = current, now
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return
		}
		if changed {
			for _, l := range m.links {
				l.checkWake(now)
			}
		}
		m.syncAll()
		m.mu.Unlock()
	}
}
func (m *manager) view() overview {
	m.revision++
	local := netipc.LocalNetworks()
	desired := m.desired(local)
	v := overview{Stamp: m.shareStamp(), LocalRank: m.cfg.LocalRank, Access: m.accessStatus(), Revision: m.revision, Self: m.cfg.Self, Peers: []peerView{}, Rules: []ruleView{}, Logs: append([]record{}, m.logs...)}
	v.Requests = slices.Clone(m.mail.views)
	v.Blocked = slices.Clone(m.mail.blocked)
	v.DirectoryError = m.mail.note
	for _, p := range m.cfg.Peers {
		pv := peerView{device: p.device, Status: "paused", Services: []resource{}}
		if l := m.links[p.ID]; l != nil {
			pv.Status, pv.Note = l.status, l.note
			pv.Version, pv.PathFailure = l.peerVersion, l.pathFailure

			if l.online {
				report := l.localReport()
				pv.LocalReport, pv.RemoteReport = &report, l.remoteReport
				pv.Sent, pv.Received = l.tx.Load(), l.rx.Load()
				pv.Sharing = l.usage.snapshot(time.Now())
				pv.UploadRate, pv.DownloadRate = l.rates.sample(time.Now(), pv.Sent, pv.Received)
				pv.Saved, pv.Assets = l.saved.Load(), true

				{

					pv.Transport, pv.Latency = l.demandStatus()

					pv.Control = "加密同步 · 按需组网"
					if report.Frozen {
						pv.Control = "同步中断 · 已暂停新访问"
					}

					report.Stage = pv.Transport
				}
				for _, s := range l.remote {
					r := resource{service: s}
					r.Route = m.routeStatus(l, s, local, desired)
					m.describeResource(l, &r, desired)
					if r.Source == "" {
						switch {
						case r.Original == "ready" || r.Entry != 0 || (r.Original == "" && r.Route == "ready"):
							r.Source = p.Name
						case r.Route == "local" && r.Original == "":
							r.Source = "本地网络"
						case r.Original == "conflict" || r.Route == "shadowed":
							sc, _ := s.scope()
							if r.Original == "conflict" && m.network != nil {
								sc = m.network.origins[entryKey{l.peerID, s.ID}].scope
							}
							if sc.Valid() {
								for _, winner := range desired {
									if winner.scope.Covers(sc) {
										r.Source = winner.link.name()
										break
									}
								}
							}
						}
					}
					pv.Services = append(pv.Services, r)
				}
			}
		}
		v.Peers = append(v.Peers, pv)
	}
	snap := m.snapshot()
	for _, r := range m.cfg.Rules {
		if r.Peers == nil {
			r.Peers = []string{}
		}
		_, ok := m.target(r, snap)
		v.Rules = append(v.Rules, ruleView{r, ok})
	}
	return v
}
func validName(s string) bool {
	return strings.TrimSpace(s) != "" && len([]rune(s)) <= 48 && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) })
}
func (m *manager) dispatch(q input) overview {
	switch q.Action {
	case "request", "approve", "decline", "withdraw", "block", "unblock", "syncdevices":
		err := m.enroll(q)
		m.mu.Lock()
		defer m.mu.Unlock()
		v := m.view()
		if err != nil {
			v.Error = err.Error()
		}
		return v
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	err := m.apply(q)
	v := m.view()
	if err != nil {
		v.Error = err.Error()
	}
	return v
}
func (m *manager) apply(q input) error {
	if m.stopped {
		return errors.New("客户端已退出")
	}
	q.Name = strings.TrimSpace(q.Name)
	i := m.peer(q.ID)
	j := slices.IndexFunc(m.cfg.Rules, func(r rule) bool { return r.ID == q.ID })
	missing := errors.New("设备或共享已变更，请刷新后重试")
	old := m.cfg
	m.cfg.Peers = slices.Clone(old.Peers)
	m.cfg.Rules = slices.Clone(old.Rules)
	switch q.Action {
	case "state":
		return nil
	case "shutdown":
		m.stopped = true
		if m.bus != nil {
			m.bus.cancel()
		}
		m.stopNetwork("")
		for _, l := range m.links {
			l.stop()
		}
		if m.eventWriter != nil {
			m.eventWriter.close()
		}
		m.lock.Close()
		return nil
	case "entry", "check", "original":
		return m.serviceAction(q)
	case "component":
		if !canManageComponent || m.managing || m.network != nil || (!q.Enabled && !m.cfg.RemoteOff) {
			return errors.New("请先关闭远程访问，等待网络组件停止")
		}
		m.managing = true
		m.componentError = ""
		go func() {
			err := configureComponent(q.Enabled)
			m.mu.Lock()
			defer m.mu.Unlock()
			m.managing = false
			if err != nil {
				m.componentError = "系统授权已取消或操作失败，请检查安装包与管理员权限。"
				var issue componentIssue
				if errors.As(err, &issue) {
					m.componentError = issue.Error()
				}
				return
			}
			m.netNote = ""
			m.ensureAccess()
		}()
		return nil
	case "network":
		m.componentError = ""
		m.cfg.RemoteOff = !q.Enabled
		if err := m.save(); err != nil {
			m.cfg = old
			return errors.New("未能保存远程访问设置")
		}
		if !q.Enabled {
			for _, l := range m.links {
				l.outbound.retire(true)
			}
			m.stopNetwork("")
			return nil
		}
		m.netNote = ""
		m.ensureAccess()
		return nil
	case "receive":
		if i < 0 {
			return missing
		}
		m.cfg.Peers[i].NoAccess = !q.Enabled
	case "rename":
		if !validName(q.Name) {
			return errors.New("请输入 1 到 48 个字符的设备名称")
		}
		if q.ID == m.cfg.Self.ID {
			m.cfg.Self.Name = q.Name
		} else if i >= 0 {
			m.cfg.Peers[i].Name = q.Name
		} else {
			return missing
		}
	case "enable", "forget":
		if i < 0 {
			return missing
		}
		if q.Action == "enable" {
			m.cfg.Peers[i].Paused = !q.Enabled
		} else {
			if i < m.cfg.LocalRank {
				m.cfg.LocalRank--
			}
			m.cfg.Peers = slices.Delete(m.cfg.Peers, i, i+1)
			for k, r := range m.cfg.Rules {
				r.Peers = slices.DeleteFunc(slices.Clone(r.Peers), func(id string) bool { return id == q.ID })
				if len(r.Peers) == 0 {
					r.Enabled = false
				}
				m.cfg.Rules[k] = r
			}
		}
	case "order":
		// Accept legacy remote-only orders without changing the local slot.
		rank := m.cfg.LocalRank
		if len(q.Peers) == len(m.cfg.Peers)+1 {
			rank = slices.Index(q.Peers, m.cfg.Self.ID)
			if rank < 0 {
				return missing
			}
			q.Peers = slices.Delete(slices.Clone(q.Peers), rank, rank+1)
		}
		if len(q.Peers) != len(m.cfg.Peers) {
			return missing
		}
		seen := map[string]bool{}
		var peers []trust
		for _, id := range q.Peers {
			k := m.peer(id)
			if k < 0 || seen[id] {
				return missing
			}
			seen[id] = true
			peers = append(peers, m.cfg.Peers[k])
		}
		m.cfg.LocalRank = rank
		m.cfg.Peers = peers
	case "save", "batch", "permissions":
		if err := m.changeRules(q); err != nil {
			m.cfg = old
			return err
		}
	case "toggle", "remove":
		if j < 0 {
			return missing
		}
		if q.Action == "remove" {
			m.cfg.Rules = slices.Delete(m.cfg.Rules, j, j+1)
		} else {
			r := m.cfg.Rules[j]
			if _, ok := m.target(r, m.snapshot()); q.Enabled && (!ok || len(r.Peers) == 0) {
				return errors.New("请编辑共享，重新确认网络和授权设备")
			}
			m.cfg.Rules[j].Enabled = q.Enabled
		}
	case "clear":
		if err := m.clearEvents(); err != nil {
			return err
		}
		m.logs = nil
		return nil
	default:
		return errors.New("不支持的操作")
	}
	if e := m.save(); e != nil {
		m.cfg = old
		return errors.New("未能保存，操作未生效")
	}
	if q.Action == "enable" || q.Action == "forget" {
		if l := m.links[q.ID]; l != nil {
			l.stop()
			delete(m.links, q.ID)
		}
		if q.Action == "enable" && q.Enabled {
			m.start(m.cfg.Peers[i])
		}
	}
	m.refreshRoutes()
	m.syncAll()
	return nil
}

var singleton struct {
	sync.Mutex
	m *manager
}

func processJSON(b []byte) []byte {
	var q input
	if len(b) > 131072 || json.Unmarshal(b, &q) != nil {
		return []byte(`{"error":"指令无效"}`)
	}
	if q.Action == "probewebsite" {
		return probeWebsiteJSON(q)
	}
	if err := protectControl(q); err != nil {
		v, _ := json.Marshal(map[string]string{"error": err.Error()})
		return v
	}
	singleton.Lock()

	if singleton.m == nil {
		dir, e := os.UserConfigDir()
		if e == nil {
			singleton.m, e = loadManager(filepath.Join(dir, "com.linkx.desktop", "devices-v3.json"), false)
			if e == nil {
				singleton.m.mail.url = discoveryAPI + "/devices"
				go singleton.m.watchRequests()
			}
		}
		if e != nil {
			singleton.Unlock()
			v, _ := json.Marshal(map[string]string{"error": e.Error()})
			return v
		}
	}
	m := singleton.m
	singleton.Unlock()
	if q.Action == "probegrant" {
		out, _ := json.Marshal(map[string]string{"result": m.probeGrant(q.ID)})
		return out
	}
	if q.Action != "shutdown" {
		m.mu.Lock()
		if !m.stopped && m.launch == nil {
			m.launch = launchHelper
			m.ensureAccess()
		}
		m.mu.Unlock()
	}
	data, _ := json.Marshal(m.dispatch(q))
	return data
}
