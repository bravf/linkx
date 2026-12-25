// Package netipc is the private, per-launch connection between LinkX and its
// network helper. Only control messages use framing. Streams carry raw TCP.
package netipc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"time"
)

const MTU = 1380
const MaxServices = 32*48 + 64 + 512 // base grants plus opt-in name routes

type Message struct {
	Packets   bool             `json:"packetsV1,omitempty"`
	Zones     []string         `json:"zones,omitempty"`
	Query     string           `json:"query,omitempty"`
	Scopes    []Scope          `json:"s,omitempty"`
	Token     string           `json:"t,omitempty"`
	Kind      string           `json:"k"`
	Addresses []netip.AddrPort `json:"a,omitempty"`
	Error     string           `json:"e,omitempty"`
}

func Write(w io.Writer, m Message) error {
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	if len(b) > 1024*1024 {
		return errors.New("network message too large")
	}
	_, e = w.Write(binary.BigEndian.AppendUint32(nil, uint32(len(b))))
	if e == nil {
		_, e = w.Write(b)
	}
	return e
}
func Read(r io.Reader) (Message, error) {
	var m Message
	var n [4]byte
	if _, e := io.ReadFull(r, n[:]); e != nil {
		return m, e
	}
	size := binary.BigEndian.Uint32(n[:])
	if size == 0 || size > 1024*1024 {
		return m, errors.New("invalid network message size")
	}
	b := make([]byte, size)
	if _, e := io.ReadFull(r, b); e != nil {
		return m, e
	}
	return m, json.Unmarshal(b, &m)
}
func Listen() (net.Listener, string, error) {
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return nil, "", e
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"linkx.localhost"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, t, t, pub, priv)
	if e != nil {
		return nil, "", e
	}
	ln, e := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}}, MinVersion: tls.VersionTLS13})
	return ln, base64.RawURLEncoding.EncodeToString(der), e
}

type Client struct {
	address, token string
	config         *tls.Config
}

func Parse(args []string) (Client, error) {
	var c Client
	bad := errors.New("invalid network session")
	if len(args) != 3 || len(args[1]) > 2048 || len(args[2]) != 32 {
		return c, bad
	}
	a, e := netip.ParseAddrPort(args[0])
	if e != nil || a.Addr() != netip.MustParseAddr("127.0.0.1") || a.Port() == 0 {
		return c, bad
	}
	b, e := base64.RawURLEncoding.DecodeString(args[1])
	if e != nil {
		return c, bad
	}
	cert, e := x509.ParseCertificate(b)
	if e != nil {
		return c, bad
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return Client{args[0], args[2], &tls.Config{RootCAs: roots, ServerName: "linkx.localhost", MinVersion: tls.VersionTLS13}}, nil
}
func (c Client) Connect(ctx context.Context, kind string, addresses ...netip.AddrPort) (net.Conn, error) {
	d := tls.Dialer{Config: c.config, NetDialer: &net.Dialer{Timeout: 5 * time.Second}}
	conn, e := d.DialContext(ctx, "tcp4", c.address)
	if e != nil {
		return nil, e
	}
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if e = Write(conn, Message{Token: c.token, Kind: kind, Addresses: addresses}); e != nil {
		conn.Close()
		return nil, e
	}
	conn.SetWriteDeadline(time.Time{})
	return conn, nil
}
func LocalNetworks() []netip.Prefix {
	var out []netip.Prefix
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		ips, _ := i.Addrs()
		for _, a := range ips {
			p, e := netip.ParsePrefix(a.String())
			if e == nil && (p.Addr().Is4() || p.Addr().Is6() && p.Addr().IsGlobalUnicast()) && p.Bits() > 0 {
				out = append(out, p)
				// Own addresses are never displaced, regardless of priority.
				if p.Bits() < p.Addr().BitLen() {
					out = append(out, netip.PrefixFrom(p.Addr(), p.Addr().BitLen()))
				}
			}
		}
	}
	return append(out, systemNetworks(ifs)...)
}
func Allowed(ip netip.Addr, local []netip.Prefix) bool {
	if !ip.IsGlobalUnicast() || ip.Is4In6() {
		return false
	}
	for _, p := range local {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
