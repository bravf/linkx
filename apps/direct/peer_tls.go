package main

import (
	"bytes"

	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"

	"io"
	"linkx.local/direct/internal/netipc"
	"math/big"
	"net"

	"strings"
	"time"
)

const peerTLSName = "device.linkx.invalid"

func issuePeerCertificate(key ed25519.PrivateKey, now time.Time) (tls.Certificate, error) {
	t := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{peerTLSName}, NotBefore: now.Add(-10 * time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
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
	return &tls.Config{MinVersion: tls.VersionTLS13, ServerName: peerTLSName, Certificates: []tls.Certificate{local}, RootCAs: roots, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert, SessionTicketsDisabled: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) != 1 || !bytes.Equal(s.PeerCertificates[0].Raw, remote.Raw) {
				return invalidCode
			}
			return nil
		}}
}

// Bound control and service records, including the explicit TCP FIN marker.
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

func parseStream(label string) (string, string, bool) {
	v, ok := strings.CutPrefix(label, streamPrefix)
	id, req, has := strings.Cut(v, "/")
	return id, req, ok && validKey(id) && (len(req) <= 21 || netipc.ValidName(req)) && (!has || req != "")
}
