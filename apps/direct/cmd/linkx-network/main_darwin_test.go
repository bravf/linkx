package main

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPeerIdentity(t *testing.T) {
	exe, _ := os.Executable()
	out, err := exec.Command("/usr/bin/codesign", "-dv", "--verbose=4", exe).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	var hash string
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(line, "CDHash="); ok {
			hash = v
		}
	}
	if len(hash) != 40 {
		t.Fatal("missing test identity")
	}
	dir, err := os.MkdirTemp("/tmp", "linkx-auth-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", dir+"/socket")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.DialTimeout("unix", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	uid := uint32(os.Getuid())
	if !permitted(peer, uid, hash) {
		t.Fatal("kernel did not recognize signed caller")
	}
	if permitted(peer, uid+1, hash) || permitted(peer, uid, strings.Repeat("0", 40)) {
		t.Fatal("unexpected caller identity")
	}
}
