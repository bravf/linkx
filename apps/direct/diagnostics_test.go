package main

import "testing"

func TestPathDropReport(t *testing.T) {
	d := pathReport{Stage: "direct", Drops: 1, LastDrop: "timeout", RecoveryMS: 630, LastConnectMS: 123}
	if !d.valid() {
		t.Fatal("valid recovery rejected")
	}
	for _, reason := range []string{"closed", "io", "timeout"} {
		d.LastDrop = reason
		if !d.valid() {
			t.Fatal(reason)
		}
	}
	d.LastDrop = "untrusted"
	if d.valid() {
		t.Fatal("unexpected peer reason")
	}
	d.LastDrop = "closed"
	d.LastConnectMS = -1
	if d.valid() {
		t.Fatal("unexpected duration")
	}
}
