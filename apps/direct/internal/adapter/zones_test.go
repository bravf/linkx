package adapter

import (
	"context"
	"golang.org/x/net/dns/dnsmessage"
	"linkx.local/direct/internal/netipc"
	"net/netip"
	"testing"
	"time"
)

func TestScopedDNSResponse(t *testing.T) {
	ln, cert, e := netipc.Listen()
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	token := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	client, e := netipc.Parse([]string{ln.Addr().String(), cert, token})
	if e != nil {
		t.Fatal(e)
	}
	server := zoneServer{client: client, zones: []string{"*.google.com"}}
	done := make(chan bool, 1)
	go func() {
		c, e := ln.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(4 * time.Second))
		msg, e := netipc.Read(c)
		if e != nil || msg.Token != token || msg.Kind != "lookup" {
			return
		}
		q, e := netipc.Read(c)
		if e != nil || q.Query != "www.google.com" {
			return
		}
		e = netipc.Write(c, netipc.Message{Kind: "answer", Addresses: []netip.AddrPort{netip.MustParseAddrPort("198.19.17.8:0")}})
		done <- e == nil
	}()
	query := func(host string, kind dnsmessage.Type) dnsmessage.Message {
		t.Helper()
		q := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(host), Class: dnsmessage.ClassINET, Type: kind}}}
		packet, e := q.Pack()
		if e != nil {
			t.Fatal(e)
		}
		var a dnsmessage.Message
		if e = a.Unpack(server.answer(packet)); e != nil {
			t.Fatal(e)
		}
		return a
	}
	if query("x.com.", dnsmessage.TypeA).RCode != dnsmessage.RCodeRefused {
		t.Fatal("unmatched domain")
	}
	if a := query("www.google.com.", dnsmessage.TypeAAAA); len(a.Answers) > 0 || a.RCode != dnsmessage.RCodeSuccess {
		t.Fatal(a)
	}
	a := query("WWW.google.com.", dnsmessage.TypeA)
	if len(a.Answers) != 1 || a.Answers[0].Body.(*dnsmessage.AResource).A != [4]byte{198, 19, 17, 8} {
		t.Fatal(a)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("bad lookup")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
