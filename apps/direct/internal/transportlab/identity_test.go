//go:build linkx_et_test && cgo && (darwin || windows)

package transportlab

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"math/big"
	"net"
	"time"

	et "linkx.local/direct/internal/easytier"
)

type side struct {
	host bool
	code []byte
	pair et.Pair
	cfg  *tls.Config
}

func (s *side) key(label string) []byte {
	h := hmac.New(sha256.New, s.code)
	h.Write([]byte("LinkX-ABC-v1/" + label))
	return h.Sum(nil)
}
func (s *side) token(label string) string {
	return base64.RawURLEncoding.EncodeToString(s.key(label)[:24])
}
func role(host bool) string {
	if host {
		return "mac"
	}
	return "windows"
}
func (s *side) setupTLS() error {
	cert := func(host bool) (tls.Certificate, error) {
		key := ed25519.NewKeyFromSeed(s.key("test-cert/" + role(host)))
		t := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"test.linkx.invalid"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
		b, e := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
		if e != nil {
			return tls.Certificate{}, e
		}
		leaf, e := x509.ParseCertificate(b)
		return tls.Certificate{Certificate: [][]byte{b}, PrivateKey: key, Leaf: leaf}, e
	}
	a, e := cert(s.host)
	if e != nil {
		return e
	}
	b, e := cert(!s.host)
	if e != nil {
		return e
	}
	pool := x509.NewCertPool()
	pool.AddCert(b.Leaf)
	s.cfg = &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"linkx-abc-2"}, ServerName: "test.linkx.invalid", RootCAs: pool, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, Certificates: []tls.Certificate{a}, SessionTicketsDisabled: true}
	return nil
}
func (s *side) tcp(ctx context.Context) (net.Conn, error) {
	raw, e := s.pair.Connect(ctx)
	if e != nil {
		return nil, e
	}
	cfg := s.cfg.Clone()
	var c *tls.Conn
	if s.host {
		c = tls.Server(raw, cfg)
	} else {
		c = tls.Client(raw, cfg)
	}
	if e = c.HandshakeContext(ctx); e != nil {
		raw.Close()
		return nil, e
	}
	return c, nil
}
