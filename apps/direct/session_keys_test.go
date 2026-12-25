package main

import (
	"crypto/tls"

	"testing"
	"time"

	"crypto/ed25519"
	"crypto/rand"
)

func TestPathRenewal(t *testing.T) {
	issue := func() tls.Certificate {
		_, key, _ := ed25519.GenerateKey(rand.Reader)
		c, err := issuePeerCertificate(key, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	original, other := issue(), issue()
	a := &link{online: true, sessionKeys: &sessionKeys{local: original}, queue: make(chan message, 1)}
	b := &link{online: true, sessionKeys: &sessionKeys{remote: original.Leaf}}
	later := time.Now().Add(51 * time.Minute)
	a.renewPathCertificate(later)
	select {
	case msg := <-a.queue:
		if err := b.receive(msg, false); err == nil {
			t.Fatal("future certificate accepted")
		}
		if err := b.acceptPathCertificate(msg.Key, later); err != nil {
			t.Fatal(err)
		}
		if !b.sessionKeys.remote.Equal(a.sessionKeys.local.Leaf) {
			t.Fatal("new certificate not pinned")
		}
		if b.acceptPathCertificate(msg.Key, later) == nil {
			t.Fatal("replayed renewal")
		}
		b.sessionKeys.remote = other.Leaf
		if b.acceptPathCertificate(msg.Key, later) == nil {
			t.Fatal("incorrect key")
		}
	default:
		t.Fatal("missing renewal")
	}
}
