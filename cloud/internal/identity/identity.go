// Package identity provides short-lived, individually trusted identities for the
// two-host lab. Keys are generated on the machine where they will be used.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const (
	Mac       = "mac"
	Peer      = "peer"
	Discovery = "discovery"
)

func Name(role string) string { return role + ".linkx.test" }

func Generate(dir, role string) error {
	if role != Mac && role != Peer && role != Discovery {
		return errors.New("unknown role")
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	now := time.Now()
	spec := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: Name(role)},
		DNSNames: []string{Name(role)}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(30 * time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true,
	}
	if role != Discovery {
		spec.ExtKeyUsage = append(spec.ExtKeyUsage, x509.ExtKeyUsageClientAuth)
	}
	if role != Mac {
		spec.ExtKeyUsage = append(spec.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
	}
	der, err := x509.CreateCertificate(rand.Reader, spec, spec, pub, key)
	if err != nil {
		return err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	write := func(suffix, kind string, v []byte, mode os.FileMode) error {
		f, e := os.OpenFile(filepath.Join(dir, role+suffix), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if e != nil {
			return e
		}
		defer f.Close()
		return pem.Encode(f, &pem.Block{Type: kind, Bytes: v})
	}
	if err = write(".key", "PRIVATE KEY", secret, 0600); err != nil {
		return err
	}
	return write(".crt", "CERTIFICATE", der, 0644)
}

func Config(dir, keyDir, role string, server bool, trusted ...string) (*tls.Config, error) {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, role+".crt"), filepath.Join(keyDir, role+".key"))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	for _, name := range trusted {
		data, err := os.ReadFile(filepath.Join(dir, name+".crt"))
		if err != nil {
			return nil, err
		}
		block, rest := pem.Decode(data)
		if block == nil || len(rest) != 0 || block.Type != "CERTIFICATE" {
			return nil, errors.New("invalid lab certificate")
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		if c.IsCA || len(c.DNSNames) != 1 || c.DNSNames[0] != Name(name) {
			return nil, errors.New("certificate role mismatch")
		}
		pool.AddCert(c)
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}}
	if server {
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	} else {
		if len(trusted) != 1 {
			return nil, errors.New("expected one server identity")
		}
		cfg.RootCAs = pool
		cfg.ServerName = Name(trusted[0])
	}
	return cfg, nil
}
