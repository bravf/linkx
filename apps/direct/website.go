package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/net/publicsuffix"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// This stamp also keeps older sharing clients from interpreting the new rule as a legacy endpoint.
const websiteGrant = "website-v1"

type websiteOptions struct {
	Subdomains bool `json:"subdomains"`
	HTTPS      bool `json:"https"`
	HTTP       bool `json:"http"`
	System     bool `json:"system"`
}

func (w websiteOptions) ports() []int {
	var ports []int
	if w.HTTPS {
		ports = append(ports, 443)
	}
	if w.HTTP {
		ports = append(ports, 80)
	}
	return ports
}
func (r rule) validWebsite() bool {
	w := r.Website
	if w == nil || (!w.HTTPS && !w.HTTP) || r.Port != w.ports()[0] || !r.Dynamic || !r.valid() || r.wildcard() {
		return false
	}
	_, err := publicsuffix.EffectiveTLDPlusOne(r.Domain)
	return err == nil && (!w.Subdomains || netipc.ValidPattern("*."+r.Domain))
}
func websiteRule(q input) (rule, error) {
	if strings.ContainsAny(q.Domain, "\r\n\x00") {
		return rule{}, errors.New("网站域名格式错误")
	}
	if q.Website == nil || len(q.Website.ports()) == 0 || q.Port != 0 || q.IP != "" {
		return rule{}, errors.New("网站仅支持 HTTPS（443）和 HTTP（80），请至少选择一项")
	}
	opts := *q.Website
	r := rule{Website: &opts, Enabled: !q.Draft, Network: websiteGrant, Peers: slices.Clone(q.Peers),
		service: service{ID: q.ID, Name: q.Name, Dynamic: true, Endpoint: true, Port: opts.ports()[0], Domain: strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Domain), "."))}}
	if !r.validWebsite() {
		return rule{}, errors.New("请输入网站域名，例如 example.com。通配范围请用「包含子域名」选择")
	}
	return r, nil
}

// One local edit produces one atomic snapshot of ordinary domain grants. Older
// receivers see stable IDs and never need to know the publisher's proxy settings.
func (r rule) websiteParts() []service {
	if r.Website == nil {
		return []service{r.service}
	}
	if !r.validWebsite() {
		return nil
	}
	names := []string{r.Domain}
	if r.Website.Subdomains {
		names = append(names, "*."+r.Domain)
	}
	var out []service
	for _, domain := range names {
		for _, port := range r.Website.ports() {
			s := r.service
			s.Domain, s.Port = domain, port
			h := sha256.Sum256([]byte(fmt.Sprintf("linkx/site/%s/%s/%d", r.ID, domain, port)))
			s.ID = base64.RawURLEncoding.EncodeToString(h[:24])
			out = append(out, s)
		}
	}
	return out
}

type proxySelector func(string, int) (proxyRoute, error)

func websiteTarget(parent context.Context, host string, port int, follow bool, dns resolver, selectProxy proxySelector) (target, error) {
	if !netipc.ValidPattern(host) || strings.HasPrefix(host, "*.") || (port != 80 && port != 443) {
		return target{}, errors.New("网站域名或端口未获授权")
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	var route proxyRoute
	if follow {
		var err error
		route, err = selectProxy(host, port)
		if err != nil {
			return target{}, err
		}
	}
	// Check local results before handing the approved hostname to the trusted system proxy.
	// With a proxy resolve one family at a time, including for IPv6-only websites.
	family := "ip"
	if route.kind != "" {
		family = "ip4"
	}
	ips, err := dns.LookupNetIP(ctx, family, host+".")
	if family == "ip4" && len(ips) == 0 && ctx.Err() == nil {
		ips, err = dns.LookupNetIP(ctx, "ip6", host+".")
	}
	if err != nil || ctx.Err() != nil || len(ips) == 0 {
		return target{proxy: route}, errors.New("网站域名解析失败")
	}
	nets := currentBindings()
	for _, ip := range ips {
		if !publicDestination(ip.Unmap(), nets) {
			return target{proxy: route}, errors.New("域名解析含内网、本机或保留地址，已阻止")
		}
	}
	if route.kind != "" {
		return target{addr: netip.AddrPortFrom(ips[0].Unmap(), uint16(port)), proxy: route, websiteHost: host, endpoint: true}, nil
	}
	return routedTargets(ips, port, nets)
}

type websiteResult struct {
	Port   int    `json:"port"`
	Route  string `json:"route"`
	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

func probeWebsite(ctx context.Context, host string, port int, follow bool) websiteResult {
	r := websiteResult{Port: port}
	t, err := websiteTarget(ctx, host, port, follow, net.DefaultResolver, systemProxy)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	r.Route = t.proxy.label()
	scheme := "https"
	if port == 80 {
		scheme = "http"
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, scheme+"://"+host+"/", nil)
	// No cookies, redirects, authentication, user paths or decrypted peer traffic.
	tr := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return t.dial(ctx) }}
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		switch {
		case errors.Is(err, errProxy):
			r.Error = errProxy.Error()
		case ctx.Err() != nil:
			r.Error = "检测超时"
		case port == 443:
			r.Error = "HTTPS 连接或证书验证失败"
		default:
			r.Error = "HTTP 连接失败"
		}
		return r
	}
	resp.Body.Close()
	r.Status = resp.StatusCode
	return r
}

var websiteChecks = make(chan struct{}, 4)

func probeWebsiteJSON(q input) []byte {
	r, err := websiteRule(q)
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		return b
	}
	select {
	case websiteChecks <- struct{}{}:
		defer func() { <-websiteChecks }()
	default:
		return []byte(`{"error":"正在检测其他网站，请稍后重试"}`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ports := r.Website.ports()
	out := make([]websiteResult, len(ports))
	done := make(chan bool, len(ports))
	for i, p := range ports {
		go func() { out[i] = probeWebsite(ctx, r.Domain, p, r.Website.System); done <- true }()
	}
	for range ports {
		<-done
	}
	b, _ := json.Marshal(map[string]any{"results": out})
	return b
}
