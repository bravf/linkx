package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"linkx.local/direct/internal/netipc"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"github.com/pion/webrtc/v4"
)

// The relay certificate is covered by the authenticated SDP exchange.
const relayAttribute = "a=x-linkx-relay-v1:"
const relayName = "relay-peer.linkx.invalid"

func advertiseRelay(d *webrtc.SessionDescription) (tls.Certificate, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	local, err := issuePeerCertificate(key, time.Now())
	if err != nil {
		return tls.Certificate{}, err
	}
	d.SDP = strings.Replace(d.SDP, "\nm=application ", "\n"+relayAttribute+base64.RawURLEncoding.EncodeToString(local.Certificate[0])+"\r\nm=application ", 1)
	return local, nil
}
func issuePeerCertificate(key ed25519.PrivateKey, now time.Time) (tls.Certificate, error) {
	t := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{relayName}, NotBefore: now.Add(-10 * time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}
func relayCert(sdp string) *x509.Certificate {
	if strings.Count(sdp, "\n"+relayAttribute) != 1 {
		return nil
	}
	_, rest, _ := strings.Cut(sdp, "\n"+relayAttribute)
	raw, _, _ := strings.Cut(rest, "\r\n")
	return parsePeerCertificate(raw)
}
func parsePeerCertificate(raw string) *x509.Certificate {
	if len(raw) > 1536 {
		return nil
	}
	der, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil || cert.PublicKeyAlgorithm != x509.Ed25519 || cert.IsCA {
		return nil
	}
	return cert
}
func peerTLS(local tls.Certificate, remote *x509.Certificate) *tls.Config {
	roots := x509.NewCertPool()
	roots.AddCert(remote)
	return &tls.Config{MinVersion: tls.VersionTLS13, ServerName: relayName, Certificates: []tls.Certificate{local}, RootCAs: roots, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert, SessionTicketsDisabled: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) != 1 || !bytes.Equal(s.PeerCertificates[0].Raw, remote.Raw) {
				return invalidCode
			}
			return nil
		}}
}

// Frame yamux streams to preserve the same message boundaries and maximum
// size as the WebRTC channels, including the explicit TCP FIN marker.
type framed struct{ net.Conn }

func (c framed) Read(b []byte) (int, error) {
	var header [2]byte
	if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(header[:]))
	if n < 1 || n > 16384 || n > len(b) {
		return 0, io.ErrShortBuffer
	}
	return io.ReadFull(c.Conn, b[:n])
}
func (c framed) Write(b []byte) (int, error) {
	if len(b) < 1 || len(b) > 16384 {
		return 0, io.ErrShortBuffer
	}
	frame := wirePool.Get().(*[16386]byte)
	defer wirePool.Put(frame)
	buf := frame[:2+len(b)]
	binary.BigEndian.PutUint16(buf, uint16(len(b)))
	copy(buf[2:], b)
	n, err := c.Conn.Write(buf)
	if n != len(buf) && err == nil {
		err = io.ErrShortWrite
	}
	return max(0, n-2), err
}
func (c framed) Close() error {
	_ = c.Conn.SetDeadline(time.Now())
	return c.Conn.Close()
}

type relaySocket struct {
	ws    *websocket.Conn
	reply *http.Response
}

// Give LAN ICE a head start. If it is still pending, overlap only the
// authenticated cloud upgrade. TLS, hello and any services wait for selection.
func prepareRelay(parent context.Context, ticket string) (<-chan relaySocket, <-chan struct{}, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, 18*time.Second)
	ready := make(chan relaySocket)
	connected := make(chan struct{})
	go func() {
		defer close(ready)
		select {
		case <-ctx.Done():
			return
		case <-time.After(180 * time.Millisecond):
		}
		opts := &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + ticket}}, HTTPClient: relayClient}
		opts.HTTPHeader.Set("LinkX-Lane-Repair", "1")
		ws, reply, err := websocket.Dial(ctx, discoveryAPI+"/relay", opts)
		if err != nil {
			return
		}
		close(connected)
		select {
		case ready <- relaySocket{ws, reply}:
		case <-ctx.Done():
			ws.CloseNow()
		}
	}()
	return ready, connected, cancel
}
func (l *link) useRelay(local tls.Certificate, remote *x509.Certificate, prepared <-chan relaySocket) error {
	m := l.m
	m.mu.Lock()

	begin := time.Now()
	l.relayed = true
	l.note = "正在连接加密中继"
	m.mu.Unlock()
	err := errors.New("直连失败，无法连接中继，请检查网络后重试")
	ctx, cancel := context.WithTimeout(l.ctx, 20*time.Second)
	defer cancel()
	var sock relaySocket
	select {
	case sock = <-prepared:
	case <-ctx.Done():
		return ctx.Err()
	}
	if sock.ws == nil {
		return err
	}
	ws, reply := sock.ws, sock.reply
	var e error
	defer ws.CloseNow()
	stop := context.AfterFunc(l.ctx, func() { ws.CloseNow() })
	defer stop()
	raw := websocket.NetConn(l.ctx, ws, websocket.MessageBinary)
	ws.SetReadLimit(64 << 10)
	cfg := peerTLS(local, remote)
	var secure *tls.Conn
	if l.host {
		secure = tls.Server(raw, cfg)
	} else {
		secure = tls.Client(raw, cfg)
	}
	if secure.HandshakeContext(ctx) != nil {
		return errors.New("中继握手失败，未建立端到端加密连接")
	}
	settings := yamux.DefaultConfig()
	settings.LogOutput = io.Discard
	settings.EnableKeepAlive = false
	settings.AcceptBacklog = 96
	settings.MaxStreamWindowSize = 1024 * 1024
	settings.StreamOpenTimeout = 12 * time.Second
	settings.StreamCloseTimeout = 10 * time.Second
	var session *yamux.Session
	if l.host {
		session, e = yamux.Server(secure, settings)
	} else {
		session, e = yamux.Client(secure, settings)
	}
	if e != nil {
		return err
	}
	defer session.Close()
	var control net.Conn
	if l.host {
		control, e = session.AcceptStreamWithContext(ctx)
	} else {
		control, e = session.Open()
	}
	if e != nil {
		return err
	}
	cancel()
	m.mu.Lock()
	l.perf.relaySetup.record(begin)
	l.mux = session
	dataCtx, cancelData := context.WithCancel(l.ctx)
	defer cancelData()
	if l.extraTickets[0] != "" {
		lease := reply.Header.Get("LinkX-Lane-Lease")
		l.startData = func() {
			creds := l.upgrade
			if creds == nil {
				creds = &upgrade{local: local, remote: remote}
			}
			l.startRelayLanes(dataCtx, creds, lease)
		}
	}
	l.upgrade = newUpgrade(m.engine, secure.ConnectionState(), local, remote)
	l.note = ""
	m.mu.Unlock()
	go l.acceptServices(session)
	err = l.control(framed{control})
	if !errors.Is(err, errControlLost) || l.ctx.Err() != nil {
		return err
	}
	// Make sure the other endpoint sees the same transport loss even if
	// only our reader timed out. Never promote an unauthenticated session.
	cancelData()
	ws.CloseNow()
	session.Close()
	return l.promoteControl()
}

func (l *link) acceptServices(session *yamux.Session) { l.acceptOn(session, nil, session == l.mux) }
func (l *link) acceptOn(session *yamux.Session, d *directPath, relay bool) {
	// A delayed stream label must not block other clients for six seconds.
	// Bound unclassified streams independently of the active grant limit.
	pending := make(chan struct{}, 96)
	for {
		stream, err := session.Accept()
		if err != nil {
			return
		}
		select {
		case pending <- struct{}{}:
			go func() {
				defer func() { <-pending }()
				l.readServiceLabel(session, &pathConn{stream, d, relay})
			}()
		default:
			stream.Close()
		}
	}
}

func (l *link) readServiceLabel(session *yamux.Session, stream net.Conn) {
	c := framed{stream}
	c.SetReadDeadline(time.Now().Add(6 * time.Second))
	var label [320]byte
	n, err := c.Read(label[:])
	c.SetReadDeadline(time.Time{})
	if err == nil && string(label[:n]) == rendezvousLabel {
		if !l.admitRendezvous(session, stream) {
			c.Close()
		}
		return
	}
	id, request, valid := parseStream(string(label[:n]))
	if err != nil || !valid {
		c.Close()
		return
	}
	go l.serve(id, request, c)
}
func parseStream(label string) (string, string, bool) {
	v, ok := strings.CutPrefix(label, streamPrefix)
	id, req, has := strings.Cut(v, "/")
	return id, req, ok && validKey(id) && (len(req) <= 21 || netipc.ValidName(req)) && (!has || req != "")
}

// The standby stream was reserved inside the same mutually authenticated
// direct session. Both sides replace queued deltas with a full snapshot.
// Live grants keep their cancellation contexts, including active streams.
func (l *link) promoteControl() error {
	m := l.m
	m.mu.Lock()
	d := l.preferred.Load()
	if m.stopped || l.ctx.Err() != nil || !l.online || !l.standby || m.links[l.peerID] != l || d == nil || d.control == nil || d.mux.IsClosed() {
		m.mu.Unlock()
		return errControlLost
	}
	l.directControl = true
	l.pendingServices = nil
	l.queue = make(chan message, 32)
	l.lastPong = time.Now()
	l.publishGrants(m.snapshot(), true)
	l.send(message{Kind: "ping", Stamp: time.Now().UnixMilli()})
	m.log(l.name(), "中继已断开，直连接管授权同步和心跳")
	m.mu.Unlock()
	return l.controlLoop(framed{d.control}, false)
}

// Dedicated, single-use authenticated data sockets isolate bulk traffic from
// control and discovery. Loss of either leaves the other and primary usable.
func (l *link) startRelayLanes(ctx context.Context, u *upgrade, lease string) {
	pool := &lanePool{relay: true, repair: lease != "" && l.adaptive}
	l.relayPool.Store(pool)
	for i, ticket := range l.extraTickets {
		go func() {
			backoff := time.Second
			for ctx.Err() == nil {
				if ticket != "" && pool.serveRelay(ctx, l, u, i, ticket) {
					backoff = time.Second
				}
				ticket = ""
				if !pool.repair {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(jitter(backoff)):
				}
				for l.parkRelay(i) {
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
				ticket = freshTicket(ctx, lease, i)
				backoff = min(20*time.Second, backoff*2)
			}
		}()
	}
}

// Keep one warm fallback. Retire the other only after both sides report
// direct, and only if the server can issue a fresh single-use ticket.
func (l *link) parkRelay(i int) bool {
	if i == 0 {
		return false
	}
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	d := l.preferred.Load()
	return d != nil && !d.suspect.Load() && !d.mux.IsClosed() && time.Since(d.since) > laneIdle && l.remoteReport != nil && l.remoteReport.Stage == "direct" && time.Since(l.reportAt) < 18*time.Second
}

var relayClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func freshTicket(parent context.Context, lease string, index int) string {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, discoveryAPI+"/relay", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+lease)
	req.Header.Set("LinkX-Lane", strconv.Itoa(index))
	res, err := relayClient.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return ""
	}
	return res.Header.Get("LinkX-Relay-Ticket")
}
func (p *lanePool) serveRelay(ctx context.Context, l *link, u *upgrade, i int, ticket string) bool {
	dialCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	opts := &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + ticket}}, HTTPClient: relayClient}
	ws, _, err := websocket.Dial(dialCtx, discoveryAPI+"/relay", opts)
	stop()
	if err != nil {
		return false
	}
	defer ws.CloseNow()
	raw := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ws.SetReadLimit(64 << 10)
	return p.serveLane(ctx, l, u, i, raw)
}
