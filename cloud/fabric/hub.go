package fabric

import (
	"context"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"
	"linkx.local/cloud/fair"
)

type client struct {
	out    chan Frame
	cancel context.CancelFunc
	watch  map[string]Frame
}
type Hub struct {
	db      Registry
	mu      sync.Mutex
	clients map[string]*client
	slots   chan struct{}
}

func NewHub(db Registry) *Hub {
	return &Hub{db: db, clients: map[string]*client{}, slots: make(chan struct{}, 2048)}
}
func accept(w http.ResponseWriter, r *http.Request, slots chan struct{}, db Registry, kind string, serve func(context.Context, *websocket.Conn, Login)) {
	if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Origin") != "" {
		http.Error(w, "invalid request", 403)
		return
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		http.Error(w, "busy", 503)
		return
	}
	c, e := websocket.Accept(w, r, nil)
	if e != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	q, e := authenticate(ctx, c, db, kind)
	if e != nil {
		return
	}
	serve(ctx, c, q)
}
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	accept(w, r, h.slots, h.db, Control, h.run)
}
func (h *Hub) run(parent context.Context, c *websocket.Conn, q Login) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cl := &client{make(chan Frame, 256), cancel, map[string]Frame{}}
	h.mu.Lock()
	if prev := h.clients[q.ID]; prev != nil {
		prev.cancel()
	}
	h.clients[q.ID] = cl
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.clients[q.ID] == cl {
			delete(h.clients, q.ID)
		}
		h.mu.Unlock()
	}()
	if write(ctx, c, "ready") != nil {
		return
	}
	go func() {
		defer cancel()
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				p, end := context.WithTimeout(ctx, 6*time.Second)
				e := c.Ping(p)
				end()
				if e != nil {
					return
				}
			case f := <-cl.out:
				if Write(ctx, c, f) != nil {
					return
				}
			}
		}
	}()
	messages := rate.NewLimiter(600, 1200)
	bytes := rate.NewLimiter(512<<10, 2<<20)
	for {
		f, e := Read(ctx, c)
		if e != nil || f.Peer == q.ID || !messages.Allow() || !bytes.AllowN(time.Now(), len(f.Body)+len(f.Cert)+128) {
			return
		}
		if !h.route(cl, q.ID, f) {
			return
		}
	}
}
func (h *Hub) route(src *client, id string, f Frame) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[id] != src {
		return false
	}
	if f.Forget {
		if src.watch[f.Peer].Epoch == f.Epoch {
			delete(src.watch, f.Peer)
		}
		return true
	}
	fresh := src.watch[f.Peer].Epoch != f.Epoch
	if f.Cert != "" {
		if src.watch[f.Peer].Epoch == "" && len(src.watch) >= MaxPeers {
			return false
		}
		src.watch[f.Peer] = f
	} else if fresh {
		return true
	}
	dst := h.clients[f.Peer]
	if dst == nil || dst.watch[id].Epoch == "" || f.To != "" && dst.watch[id].Epoch != f.To {
		return true
	}
	if fresh {
		// If the first peer was waiting offline, introduce it immediately.
		other := dst.watch[id]
		if other.To == "" || other.To == f.Epoch {
			other.Peer = f.Peer
			select {
			case src.out <- other:
			default:
				return false
			}
		}
	}
	f.Peer = id
	select {
	case dst.out <- f:
	default:
		dst.cancel()
	}
	return true
}

// The gateway forwards only native wire bytes to a fixed loopback listener.
// Each private room is a separate upstream instance. Both registered devices
// have to independently present the same unguessable room and name each other.
type Factory func(context.Context, string) (string, func(), error)
type room struct {
	sides  [2]string
	online [2]bool
	ready  chan struct{}
	addr   string
	stop   func()
	ctx    context.Context
	cancel context.CancelFunc
}
type Gateway struct {
	egress  *fair.Queue
	db      Registry
	factory Factory
	slots   chan struct{}
	mu      sync.Mutex
	rooms   map[string]*room
	limit   *rate.Limiter
	active  chan struct{}
	waiting atomic.Int32
}

func NewGateway(db Registry, f Factory) *Gateway {
	limit := rate.NewLimiter(1<<20, 64<<10)
	return &Gateway{egress: fair.New(limit, 512), db: db, factory: f, slots: make(chan struct{}, 512), rooms: map[string]*room{}, active: make(chan struct{}, 32), limit: limit}
}
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	accept(w, r, g.slots, g.db, Seed, g.run)
}
func (g *Gateway) join(q Login) (*room, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.rooms[q.Network]
	if v == nil {
		if len(g.rooms) >= 128 {
			return nil, 0
		}
		ctx, cancel := context.WithCancel(context.Background())
		v = &room{sides: [2]string{q.ID, q.Peer}, ready: make(chan struct{}), ctx: ctx, cancel: cancel}
		g.rooms[q.Network] = v
	}
	i := 0
	if v.sides[1] == q.ID {
		i = 1
	}
	if v.sides[i] != q.ID || v.sides[1-i] != q.Peer || v.online[i] {
		return nil, 0
	}
	if v.ctx.Err() != nil {
		return nil, 0
	}
	v.online[i] = true
	if v.online[1-i] && v.addr == "" && v.stop == nil {
		v.stop = func() {}
		g.waiting.Add(1)
		go func() {
			select {
			case g.active <- struct{}{}:
				g.waiting.Add(-1)
			case <-v.ctx.Done():
				g.waiting.Add(-1)
				return
			}
			g.mu.Lock()
			alive := g.rooms[q.Network] == v && v.ctx.Err() == nil && v.online[0] && v.online[1]
			g.mu.Unlock()
			if !alive {
				<-g.active
				v.cancel()
				return
			}
			addr, stop, e := g.factory(v.ctx, q.Network)
			g.mu.Lock()
			if e != nil || g.rooms[q.Network] != v || v.ctx.Err() != nil {
				g.mu.Unlock()
				if stop != nil {
					stop()
				}
				<-g.active
				v.cancel()
				return
			}
			v.addr = addr
			v.stop = sync.OnceFunc(func() { stop(); <-g.active })
			close(v.ready)
			g.mu.Unlock()
		}()
	}
	return v, i
}
func (g *Gateway) leave(q Login, v *room, i int) {
	g.mu.Lock()
	v.online[i] = false
	if v.addr == "" {
		v.cancel()
	}
	if !v.online[0] && !v.online[1] {
		delete(g.rooms, q.Network)
		v.cancel()
		stop := v.stop
		g.mu.Unlock()
		if stop != nil {
			stop()
		}
		return
	}
	if v.addr != "" {
		time.AfterFunc(30*time.Second, func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.rooms[q.Network] == v && !v.online[i] {
				v.cancel()
			}
		})
	}
	g.mu.Unlock()
}
func (g *Gateway) run(ctx context.Context, c *websocket.Conn, q Login) {
	if g.factory == nil {
		return
	}
	v, i := g.join(q)
	if v == nil {
		return
	}
	defer g.leave(q, v, i)
	if write(ctx, c, "ready") != nil {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-v.ctx.Done():
		return
	case <-time.After(20 * time.Second):
		return
	case <-v.ready:
	}
	addr, e := net.ResolveTCPAddr("tcp4", v.addr)
	if e != nil || !addr.IP.IsLoopback() {
		return
	}
	raw, e := net.DialTimeout("tcp4", addr.String(), 2*time.Second)
	if e != nil {
		return
	}
	defer raw.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	wc := websocket.NetConn(ctx, c, websocket.MessageBinary)
	c.SetReadLimit(64 << 10)
	// All cloud egress from all native networks shares one budget. Do not
	// charge the same packet again on its way into the native process.
	go func() {
		defer cancel()
		b := make([]byte, 16384)
		for {
			n, e := raw.Read(b)
			if n > 0 {
				if g.egress.Wait(ctx, q.ID, n) != nil {
					return
				}
				if _, err := wc.Write(b[:n]); err != nil {
					return
				}
			}
			if e != nil {
				return
			}
		}
	}()
	go func() {
		defer cancel()
		b := make([]byte, 16384)
		for {
			n, e := wc.Read(b)
			if n > 0 {
				if _, err := raw.Write(b[:n]); err != nil {
					return
				}
			}
			if e != nil {
				return
			}
		}
	}()
	// Pressure cannot evict an active relay. Recheck ownership and demand
	// on the endpoint, which alone knows the actual service path.
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-v.ctx.Done():
			return
		case <-tick.C:
			if g.waiting.Load() > 0 && len(g.active) == cap(g.active) {
				p, end := context.WithTimeout(ctx, 5*time.Second)
				err := c.Ping(p)
				end()
				if err != nil {
					return
				}
			}
		}
	}
}
