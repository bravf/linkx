package easytier

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReducedNativeReport(t *testing.T) {
	raw := []byte(`{"my_node_info":{"stun_info":{"udp_nat_type":"SymmetricEasyInc","tcp_nat_type":"PortRestricted","public_ip":["203.0.113.1"]},"hostname":"private-node"},"events":["sensitive"]}`)
	d := parseNAT(raw)
	if d.UDP != "SymmetricEasyInc" || d.TCP != "PortRestricted" || !d.Valid() {
		t.Fatal(d)
	}
	b, _ := json.Marshal(d)
	for _, v := range []string{"203.0.", "private-node", "sensitive"} {
		if strings.Contains(string(b), v) {
			t.Fatal("exposed raw instance data")
		}
	}
	if parseNAT([]byte(`{"my_node_info":{"stun_info":{"udp_nat_type":"bad"}}}`)).UDP != "" {
		t.Fatal("unknown enum leaked")
	}
	if (Diagnostics{Join: "untrusted"}).Valid() || (Diagnostics{Code: 14}).Valid() || (Diagnostics{Coordinator: "other"}).Valid() {
		t.Fatal("invalid telemetry accepted")
	}
}
