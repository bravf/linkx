package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStateJSONUsesStableLowercaseKeys(t *testing.T) {
	b, err := json.Marshal(view{Side: "host", Phase: "invite", Code: "LX1.test", Until: 17, Active: 2})
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{"\"side\":\"host\"", "\"phase\":\"invite\"", "\"code\":\"LX1.test\"", "\"until\":17", "\"active\":2"} {
		if !strings.Contains(text, want) {
			t.Errorf("JSON missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "\"Side\"") || strings.Contains(text, "\"Phase\"") {
		t.Errorf("JSON fields must remain lowercase: %s", text)
	}
}

func TestDiscoveryInviteCode(t *testing.T) {
	id := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if got := discoveryInvite(id); got != "LX1C."+id {
		t.Fatalf("unexpected invite code %q", got)
	}
	got, cloud, err := parseDiscoveryInvite(" LX1C." + id + "\n")
	if err != nil || !cloud || got != id {
		t.Fatalf("parse got %q, %t, %v", got, cloud, err)
	}
	if _, cloud, err = parseDiscoveryInvite("LX1C.bad"); !cloud || err == nil {
		t.Fatalf("malformed cloud code was accepted: %t %v", cloud, err)
	}
	if _, cloud, err = parseDiscoveryInvite("LX1.manual"); cloud || err != nil {
		t.Fatalf("legacy code should remain available: %t %v", cloud, err)
	}
}
