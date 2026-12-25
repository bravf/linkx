package main

import (
	"context"
	"fmt"
	"linkx.local/direct/internal/easytier"
	"net/netip"
	"strings"
	"time"
)

// Sent only inside an authenticated, paired control connection. No addresses,
// interface names, identifiers, free-form errors or native snapshots on wire.
type pathReport struct {
	Startup      *easytier.Startup `json:"startup,omitempty"`
	Want         int               `json:"want,omitempty"`
	Performance  *perfReport       `json:"performance,omitempty"`
	OnlineMS     int64             `json:"onlineMS,omitempty"`
	DirectMS     int64             `json:"directMS,omitempty"`
	RelayLanes   int               `json:"relayLanes,omitempty"`
	ActiveDirect int32             `json:"activeDirect"`
	ActiveRelay  int32             `json:"activeRelay"`
	Lanes        *int              `json:"lanes,omitempty"`
	easytier.Diagnostics
	Mapped   bool   `json:"mapped"`
	IPv6     bool   `json:"ipv6"`
	Stage    string `json:"stage"`
	Seconds  uint32 `json:"seconds"`
	Restarts uint32 `json:"restarts"`
}

func (d pathReport) valid() bool {
	if d.Startup != nil && !d.Startup.Valid() {
		return false
	}
	if d.Want < 0 || d.Want > easytier.DataLanes || d.OnlineMS < 0 || d.DirectMS < 0 || d.ActiveDirect < 0 || d.ActiveRelay < 0 || d.ActiveDirect > 96 || d.ActiveRelay > 96 || d.RelayLanes < 0 || d.RelayLanes > 2 {
		return false
	}
	if d.Lanes != nil && (*d.Lanes < 0 || *d.Lanes > easytier.DataLanes) {
		return false
	}
	switch d.Stage {
	case "ice", "relay", "recheck", "starting", "stream", "identity", "ping", "standby", "direct", "retry", "unavailable":
		return d.Diagnostics.Valid()
	}
	return false
}

func candidateReport(sdp string) pathReport {
	d := pathReport{Stage: "ice"}
	for _, line := range strings.Split(sdp, "\n") {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 8 || !strings.EqualFold(f[2], "udp") || f[6] != "typ" {
			continue
		}
		ip, err := netip.ParseAddr(f[4])
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		if f[7] == "srflx" {
			d.Mapped = true
		}
		if ip.Is6() && ip.IsGlobalUnicast() && !ip.IsPrivate() && ip.As16()[0]&0xe0 == 0x20 {
			d.IPv6 = true
		}
	}
	return d
}

func (l *link) localReport() pathReport {
	d := l.diagnostic
	d.Performance = l.perf.report()
	if l.adaptive {
		d.Want = l.desiredLanes(time.Now())
	}
	d.OnlineMS, d.DirectMS = l.onlineMS, l.directMS
	d.ActiveDirect, d.ActiveRelay = l.traffic.direct.Load(), l.traffic.relay.Load()
	if pool := l.relayPool.Load(); pool != nil {
		d.RelayLanes = pool.count()
	}
	if d.Stage == "direct" {
		d.Code = 0
		if p := l.preferred.Load(); p != nil {
			if p.suspect.Load() && (p.pool == nil || p.pool.count() == 0) {
				d.Stage = "recheck"
			}
			if p.pool != nil {
				n := p.pool.count()
				d.Lanes = &n
			}
		}
	}
	if !l.pathSince.IsZero() && d.Stage != "direct" && d.Stage != "ice" {
		d.Seconds = uint32(time.Since(l.pathSince) / time.Second)
	}
	return d
}

func (l *link) heartbeat() message {
	v := message{Kind: "ping", Stamp: time.Now().UnixMilli()}
	if l.shareDiagnostic {
		d := l.localReport()
		v.Report = &d
	}
	return v
}

func (l *link) pathStage(stage, state string) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if l.ctx.Err() != nil {
		return
	}
	l.diagnostic.Stage = stage
	l.engineState = state
	if stage == "starting" {
		if !l.pathSince.IsZero() {
			l.diagnostic.Restarts++
		}
		l.pathSince = time.Now()
		l.diagnostic.Startup = nil
		l.pathFailure = ""
		l.diagnostic.Diagnostics = easytier.Diagnostics{}
	}
}

// Sampling is independent of service, ping and Connect deadlines. Closing an
// attempt cancels the sampler before a replacement instance can publish.
func (l *link) observePair(pair easytier.Pair) func() {
	source, ok := pair.(easytier.Reporter)
	if !ok {
		return func() {}
	}
	ctx, cancel := context.WithCancel(l.ctx)
	go func() {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			l.m.mu.Lock()
			skip := l.diagnostic.Stage == "direct" && l.diagnostic.UDP != "" && l.diagnostic.Code == 0 && l.diagnostic.Attempts > 0
			l.m.mu.Unlock()
			if skip {
				continue
			}
			d := source.Diagnostics()
			var startup easytier.Startup
			if sr, ok := pair.(easytier.StartupReporter); ok {
				startup = sr.Startup()
			}
			l.m.mu.Lock()
			if ctx.Err() == nil && l.online && l.m.links[l.peerID] == l && d.Valid() {
				l.diagnostic.Diagnostics = d
				if startup.Valid() && startup != (easytier.Startup{}) && (l.diagnostic.Startup == nil || l.diagnostic.Startup.PathMS == 0) {
					l.diagnostic.Startup = &startup
				}
				local := l.localReport()
				if local.Stage == "stream" && local.Seconds >= 30 {
					key := reportKey(local, l.remoteReport)
					if !l.diagnosticLogged || (key != l.lastReportKey && time.Since(l.lastReportLog) >= time.Minute) {
						l.diagnosticLogged = true
						l.lastReportLog = time.Now()
						l.lastReportKey = key
						l.m.log(l.name(), diagnosticSummary(local, l.remoteReport))
					}
				}
			}
			l.m.mu.Unlock()
		}
	}()
	return cancel
}

// Ignore ordinary timer and retry counter changes. Retain an updated
// summary if a late report, completed registration or NAT change matters.
func reportKey(d pathReport, remote *pathReport) string {
	key := func(p pathReport) string {
		return fmt.Sprintf("%s/%s/%s/%s/%s/%d", p.Stage, p.UDP, p.TCP, p.Coordinator, p.Join, p.Code)
	}
	result := key(d)
	if remote != nil && remote.valid() {
		result += "|" + key(*remote)
	}
	return result
}

func (l *link) logRecovery(err error) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if l.ctx.Err() != nil || !l.online || l.m.links[l.peerID] != l {
		return
	}
	if err == easytier.ErrLocalJoin {
		l.diagnostic.Coordinator = "waiting"
		l.diagnostic.Join = "local"
	}
	if time.Since(l.lastRecoveryLog) < 2*time.Minute {
		return
	}
	l.lastRecoveryLog = time.Now()
	l.m.log(l.name(), easytier.ConnectFailure(err)+" · "+joinDescription(l.diagnostic.Join))
}

func joinDescription(join string) string {
	return map[string]string{"local": "本机端点未接入", "bridge": "等待协调通道", "peer": "等待对端注册", "ready": "接入完成", "": "暂无分步数据"}[join]
}
func diagnosticSummary(d pathReport, remote *pathReport) string {
	describe := func(p pathReport) string {
		udp := p.UDP
		if udp == "" {
			udp = "未知"
		}
		tcp := p.TCP
		if tcp == "" {
			tcp = "未知"
		}
		coord := map[string]string{"both": "双方已接入", "connected": "已接入", "waiting": "等待接入", "unavailable": "暂不可用", "": "尚无数据"}[p.Coordinator]
		observed := func(ok bool) string {
			if ok {
				return "有"
			}
			return "未发现"
		}
		return fmt.Sprintf("UDP NAT %s，TCP NAT %s，映射%s，IPv6 候选%s，协调节点%s（%s），通道尝试 %d 次，状态码 %d，重建 %d 次", udp, tcp, observed(p.Mapped || p.UDP != ""), observed(p.IPv6), coord, joinDescription(p.Join), p.Attempts, p.Code, p.Restarts)
	}
	msg := "直连通道等待超过 30 秒 · 本机 " + describe(d)
	if remote != nil && remote.valid() {
		msg += " · 对端 " + describe(*remote)
	}
	return msg
}
