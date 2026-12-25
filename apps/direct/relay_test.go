package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestRelayPeerIdentity(t *testing.T) {
	makeCert := func() (tls.Certificate, *x509.Certificate) {
		d := webrtc.SessionDescription{SDP: "v=0\r\nm=application 1 UDP/DTLS/SCTP webrtc-datachannel\r\n"}
		c, err := advertiseRelay(&d)
		if err != nil {
			t.Fatal(err)
		}
		cert := relayCert(d.SDP)
		if cert == nil || !bytes.Equal(cert.Raw, c.Certificate[0]) || relayCert(d.SDP+d.SDP) != nil {
			t.Fatal("bad relay attribute")
		}
		return c, cert
	}
	a, ap := makeCert()
	b, bp := makeCert()
	_, other := makeCert()
	for _, test := range []struct {
		name           string
		server, client *x509.Certificate
		ok             bool
	}{{"valid", ap, bp, true}, {"wrong server", other, bp, false}, {"wrong client", ap, other, false}} {
		t.Run(test.name, func(t *testing.T) {
			// TLS alerts and handshake data can cross in flight. Use buffered TCP
			// so simultaneous writes on rejection cannot block each other.
			ln, listenErr := net.Listen("tcp4", "127.0.0.1:0")
			if listenErr != nil {
				t.Fatal(listenErr)
			}
			defer ln.Close()
			y, dialErr := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
			if dialErr != nil {
				t.Fatal(dialErr)
			}
			x, acceptErr := ln.Accept()
			if acceptErr != nil {
				y.Close()
				t.Fatal(acceptErr)
			}
			defer x.Close()
			defer y.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			server := tls.Server(x, peerTLS(a, test.client))
			client := tls.Client(y, peerTLS(b, test.server))
			results := make(chan error, 1)
			go func() {
				e := server.HandshakeContext(ctx)
				if e == nil {
					_, e = server.Write([]byte{1})
				}
				x.Close()
				results <- e
			}()
			err := client.HandshakeContext(ctx)
			if err == nil {
				_, err = io.ReadFull(client, make([]byte, 1))
			}
			y.Close()
			e := <-results
			if (err == nil && e == nil) != test.ok || ctx.Err() != nil {
				t.Fatalf("server=%v client=%v", e, err)
			}
		})
	}
}
func TestRelayMessageBoundaries(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	_ = a.SetDeadline(time.Now().Add(3 * time.Second))
	_ = b.SetDeadline(time.Now().Add(3 * time.Second))
	frames := [][]byte{{1}, bytes.Repeat([]byte{2}, 16384), {0}}
	go func() {
		for _, data := range frames {
			if _, e := (framed{a}).Write(data); e != nil {
				return
			}
		}
		_, _ = a.Write(binary.BigEndian.AppendUint16(nil, 16385))
	}()
	buf := make([]byte, 16384)
	for _, want := range frames {
		n, err := (framed{b}).Read(buf)
		if err != nil || !bytes.Equal(want, buf[:n]) {
			t.Fatal("frame boundary lost", err)
		}
	}
	if _, e := (framed{b}).Read(buf); e != io.ErrShortBuffer {
		t.Fatal("oversize frame")
	}
}
