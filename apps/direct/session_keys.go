package main

import (
	"bytes"

	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"

	"linkx.local/direct/internal/easytier"

	"time"
)

// Bind each on-demand network name to the authenticated control session.
// A fresh network secret is generated only when the grant is admitted.
type sessionKeys struct {
	name   string
	local  tls.Certificate
	remote *x509.Certificate
}

func newSessionKeys(engine easytier.Factory, state tls.ConnectionState, local tls.Certificate, remote *x509.Certificate) *sessionKeys {
	if engine == nil {
		return nil
	}
	export, err := state.ExportKeyingMaterial("EXPORTER-LinkX-Network-v5", nil, 24)
	if err != nil {
		return nil
	}
	return &sessionKeys{name: base64.RawURLEncoding.EncodeToString(export), local: local, remote: remote}
}

// Refresh only the direct-path certificate, via the already authenticated
// control channel. The public key remains pinned for the entire pairing session.
// Callers hold the manager lock. A live service connection is left untouched.
func (l *link) renewPathCertificate(now time.Time) {
	u := l.sessionKeys
	if !l.online || u == nil || u.local.Leaf == nil || now.Add(10*time.Minute).Before(u.local.Leaf.NotAfter) {
		return
	}
	key, ok := u.local.PrivateKey.(ed25519.PrivateKey)
	if !ok {
		return
	}
	fresh, err := issuePeerCertificate(key, now)
	if err != nil {
		return
	}
	u.local = fresh
	l.send(message{Kind: "et-cert-v1", Key: base64.RawURLEncoding.EncodeToString(fresh.Certificate[0])})
}
func (l *link) acceptPathCertificate(raw string, now time.Time) error {
	u := l.sessionKeys
	if !l.online || u == nil || u.remote == nil {
		return invalidCode
	}
	cert := parsePeerCertificate(raw)
	if cert == nil || !bytes.Equal(cert.RawSubjectPublicKeyInfo, u.remote.RawSubjectPublicKeyInfo) ||
		!cert.NotAfter.After(u.remote.NotAfter) || cert.NotAfter.After(now.Add(70*time.Minute)) ||
		now.Before(cert.NotBefore) || now.After(cert.NotAfter) || cert.VerifyHostname(peerTLSName) != nil ||
		cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
		return invalidCode
	}
	u.remote = cert
	return nil
}
