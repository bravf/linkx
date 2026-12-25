// Package fabric provides device-addressed control delivery and authenticated
// access to isolated native EasyTier bootstrap listeners. No service inventory,
// pair secret, native network secret or plaintext grant is held by the hub.
package fabric

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"github.com/coder/websocket"
	d "linkx.local/cloud/directory"
	"net/http"
	"time"
)

// Registry only exposes public verification keys of registered devices.
type Registry interface {
	Registered(number, id string) (string, bool)
}

const Control = "/control"
const Seed = "/seed"
const MaxPeers = 100
const maxFrame = 48 << 10

type Identity struct {
	ID, Number string
	Key        ed25519.PrivateKey
}
type Login struct{ ID, Number, Peer, Network, Signature string }
type Frame struct {
	Forget bool `json:",omitempty"`
	Peer   string
	Epoch  string
	To     string `json:",omitempty"`
	Cert   string `json:",omitempty"`
	Proof  string `json:",omitempty"`
	Seq    uint64 `json:",omitempty"`
	Ack    uint64 `json:",omitempty"`
	Body   []byte `json:",omitempty"`
}

func (f Frame) Valid() bool {
	if d.Decode(f.Peer, 24) == nil || d.Decode(f.Epoch, 24) == nil || (f.To != "" && d.Decode(f.To, 24) == nil) {
		return false
	}
	if f.Forget {
		return f.To == "" && f.Cert == "" && f.Proof == "" && len(f.Body) == 0 && f.Ack == 0 && f.Seq == 0
	}
	if f.Cert != "" {
		return len(f.Cert) <= 1536 && d.Decode(f.Proof, 24) != nil && f.Seq == 0 && len(f.Body) == 0
	}
	return f.To != "" && f.Proof == "" && len(f.Body) <= 24576 && (f.Seq == 0) == (len(f.Body) == 0)
}
func (q Login) signed(kind, nonce string) []byte {
	q.Signature = ""
	b, _ := json.Marshal([]any{"LinkX/fabric/5", kind, nonce, q})
	return b
}

var denied = errors.New("设备连接认证失败")

func write(ctx context.Context, c *websocket.Conn, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageBinary, b)
}
func read(ctx context.Context, c *websocket.Conn, v any) error {
	t, b, e := c.Read(ctx)
	if e != nil {
		return e
	}
	if t != websocket.MessageBinary {
		return denied
	}
	return json.Unmarshal(b, v)
}
func Dial(ctx context.Context, base, kind string, id Identity, peer, network string) (*websocket.Conn, error) {
	return dial(ctx, base, kind, id, peer, network, nil)
}

// The gateway sends WebSocket pings on seed sockets only under pressure.
// The hint is advisory. It cannot grant access or select a native route.
func DialSeed(ctx context.Context, base string, id Identity, peer, network string, pressure func()) (*websocket.Conn, error) {
	return dial(ctx, base, Seed, id, peer, network, func(context.Context, []byte) bool { pressure(); return true })
}
func dial(ctx context.Context, base, kind string, id Identity, peer, network string, onPing func(context.Context, []byte) bool) (*websocket.Conn, error) {
	if len(id.Key) != ed25519.PrivateKeySize {
		return nil, denied
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, base+kind, &websocket.DialOptions{OnPingReceived: onPing, HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(maxFrame)
	var nonce, reply string
	q := Login{ID: id.ID, Number: id.Number, Peer: peer, Network: network}
	if read(ctx, c, &nonce) != nil || d.Decode(nonce, 32) == nil {
		c.CloseNow()
		return nil, denied
	}
	q.Signature = d.Encode(ed25519.Sign(id.Key, q.signed(kind, nonce)))
	if write(ctx, c, q) != nil || read(ctx, c, &reply) != nil || reply != "ready" {
		c.CloseNow()
		return nil, denied
	}
	return c, nil
}
func Read(ctx context.Context, c *websocket.Conn) (f Frame, err error) {
	err = read(ctx, c, &f)
	if err == nil && !f.Valid() {
		err = denied
	}
	return
}
func Write(ctx context.Context, c *websocket.Conn, f Frame) error {
	if !f.Valid() {
		return denied
	}
	return write(ctx, c, f)
}
func authenticate(ctx context.Context, c *websocket.Conn, db Registry, kind string) (Login, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var challenge [32]byte
	rand.Read(challenge[:])
	nonce := d.Encode(challenge[:])
	var q Login
	c.SetReadLimit(2048)
	if write(ctx, c, nonce) != nil || read(ctx, c, &q) != nil {
		return q, denied
	}
	pub, ok := db.Registered(q.Number, q.ID)
	if !ok || !ed25519.Verify(d.Decode(pub, 32), q.signed(kind, nonce), d.Decode(q.Signature, 64)) {
		return q, denied
	}
	if kind == Seed {
		if d.Decode(q.Peer, 24) == nil || q.Peer == q.ID || d.Decode(q.Network, 24) == nil {
			return q, denied
		}
	} else if q.Peer != "" || q.Network != "" {
		return q, denied
	}
	c.SetReadLimit(maxFrame)
	return q, nil
}
