package easytier

import (
	"encoding/json"
	"errors"

	"fmt"
)

// Only these reduced facts may leave the native layer. The FFI's full
// instance snapshot includes IPs, peer information and event payloads.
// First occurrences relative to a single endpoint instance. Zero means
// unobserved. These values describe concurrent work, not additive durations.
type Startup struct {
	CoordinatorMS uint64 `json:"coordinatorMS,omitempty"`
	NATMS         uint64 `json:"natMS,omitempty"`
	UDPMS         uint64 `json:"udpMS,omitempty"`
	FallbackMS    uint64 `json:"fallbackMS,omitempty"`
	TCPMS         uint64 `json:"tcpMS,omitempty"`
	PathMS        uint64 `json:"pathMS,omitempty"`
	Origin        uint64 `json:"origin,omitempty"`
}

func (s Startup) Valid() bool {
	return s.Origin <= 3 && max(s.CoordinatorMS, s.NATMS, s.UDPMS, s.FallbackMS, s.TCPMS, s.PathMS) <= 86400000
}
func (s Startup) Summary() string {
	if !s.Valid() || s == (Startup{}) {
		return ""
	}
	kind := [...]string{"未判定", "UDP", "TCP", "地址直连"}[s.Origin]
	var out string
	for i, ms := range [...]uint64{s.CoordinatorMS, s.NATMS, s.UDPMS, s.FallbackMS, s.TCPMS, s.PathMS} {
		if ms > 0 {
			out += fmt.Sprintf(" · %s %d ms", [...]string{"本端接入", "UDP 判定", "UDP 调度", "UDP 后续协商", "TCP 调度", "底层接入"}[i], ms)
		}
	}
	return "首次路径 " + kind + out
}

// Each fixed event slot carries a count and last elapsed millisecond.
// Keep them separate on the wire so JavaScript never rounds a packed uint64.
type Events [33][2]uint32
type EventReporter interface{ Events() Events }
type StartupReporter interface{ Startup() Startup }

type Diagnostics struct {
	UDP         string `json:"udp"`
	TCP         string `json:"tcp"`
	Join        string `json:"join,omitempty"`
	Coordinator string `json:"coordinator"`
	Attempts    uint32 `json:"attempts"`
	Code        int    `json:"code"`
}
type Reporter interface{ Diagnostics() Diagnostics }

func ValidNAT(n string) bool {
	switch n {
	case "", "OpenInternet", "NoPAT", "FullCone", "Restricted", "PortRestricted", "Symmetric", "SymUdpFirewall", "SymmetricEasyInc", "SymmetricEasyDec":
		return true
	}
	return false
}
func (d Diagnostics) Valid() bool {

	switch d.Join {
	case "", "local", "bridge", "peer", "ready":
	default:
		return false
	}
	switch d.Coordinator {
	case "", "waiting", "connected", "both", "unavailable":
		return ValidNAT(d.UDP) && ValidNAT(d.TCP) && d.Code >= 0 && d.Code <= 13
	}
	return false
}
func parseNAT(raw []byte) Diagnostics {
	var info struct {
		Node struct {
			STUN struct {
				UDP string `json:"udp_nat_type"`
				TCP string `json:"tcp_nat_type"`
			} `json:"stun_info"`
		} `json:"my_node_info"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return Diagnostics{}
	}
	d := Diagnostics{UDP: info.Node.STUN.UDP, TCP: info.Node.STUN.TCP}
	if !ValidNAT(d.UDP) {
		d.UDP = ""
	}
	if !ValidNAT(d.TCP) {
		d.TCP = ""
	}
	return d
}

var ErrCoordination = errors.New("协调连接长时间未就绪")
var ErrLocalJoin = errors.New("本机端点未接入协调节点")

type nativeError int

func (e nativeError) Error() string { return fmt.Sprintf("直连通道错误 %d", int(e)) }

// RoutePending identifies the native NoOverlayRoute and PathNotReady statuses.
func RoutePending(err error) bool {
	return errors.Is(err, nativeError(5)) || errors.Is(err, nativeError(6))
}

func ConnectFailure(err error) string {
	switch err {
	case ErrCoordination, ErrLocalJoin:
		return err.Error() + "，正在重建直连组件"

	case nativeError(7):
		return "直连组件不支持该地址类型"
	case nativeError(8):
		return "直连监听地址已占用"
	case nativeError(10):
		return "网络已变化，正在重新建立直连"
	case nativeError(11):
		return "直连组件资源不足"
	case nativeError(13):
		return "直连组件缓冲区不足"
	}
	return "直连通道不可用"
}

// Keep peer IDs inside this function. Both endpoints reuse the same fixed
// virtual addresses inside each isolated, direction-specific network.
func targetPath(raw []byte, host bool) string {
	var snapshot struct {
		Routes []struct {
			Name string `json:"hostname"`
			Peer uint32 `json:"peer_id"`
			Next uint32 `json:"next_hop_peer_id"`
			Cost int    `json:"cost"`
		} `json:"routes"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return ""
	}
	target := "linkx-1"
	if host {
		target = "linkx-2"
	}
	result := ""
	for _, r := range snapshot.Routes {
		if r.Name != target {
			continue
		}
		if result != "" || r.Peer == 0 || r.Next == 0 {
			return ""
		}
		switch {
		case r.Next == r.Peer && r.Cost == 1:
			result = "direct"
		case r.Next != r.Peer && r.Cost > 1:
			result = "relay"
		default:
			return ""
		}
	}
	return result
}
