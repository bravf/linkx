//go:build cgo && (windows || darwin)

// linkx-bench runs one bounded transfer comparison between two trusted peers.
// No production configuration, arbitrary destinations or host routes are read here.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"linkx.local/direct/internal/easytier"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"
)

// Only set at build time. The host restricts access to locally forwarded traffic.
var target string

const version = "3"

const block = 64 << 10
const total = 16 << 20
const lanes = 4

type stage struct {
	mode string
	n    int
}

var schedule = []stage{{"ET", 1}, {"LX", 1}, {"ET", 4}, {"LX", 4}, {"LX", 4}, {"ET", 4}, {"LX", 1}, {"ET", 1}}

type streams [lanes]net.Conn

func (s streams) close() {
	for _, c := range s {
		if c != nil {
			c.Close()
		}
	}
}
func randomID() string {
	var v [24]byte
	rand.Read(v[:])
	return base64.RawURLEncoding.EncodeToString(v[:])
}
func send(c net.Conn, p []byte) error {
	for len(p) > 0 {
		n, e := c.Write(p[:min(len(p), block)])
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
func recv(c net.Conn, p []byte) error { _, e := io.ReadFull(c, p); return e }
func expect(c net.Conn, b byte) error {
	var x [1]byte
	if e := recv(c, x[:]); e != nil {
		return e
	}
	if x[0] != b {
		return errors.New("stage mismatch")
	}
	return nil
}
func together(s streams, n int, f func(int, net.Conn) error) error {
	ch := make(chan error, n)
	for i, c := range s[:n] {
		go func() { ch <- f(i, c) }()
	}
	var err error
	for range n {
		if e := <-ch; e != nil && err == nil {
			err = e
			s.close()
		}
	}
	return err
}
func channel(ctx context.Context, p easytier.Pair, idx int) (net.Conn, error) {
	if idx == 0 {
		return p.Connect(ctx)
	}
	for ctx.Err() == nil {
		c, e := p.(easytier.LaneConnector).ConnectLane(ctx, idx-1)
		if e == nil {
			return c, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return nil, ctx.Err()
}
func run(ctx context.Context, host bool, f easytier.Factory, session string, open func(context.Context, int) (net.Conn, error)) error {
	setup, stop := context.WithTimeout(ctx, 80*time.Second)
	defer stop()
	log.Print("Starting independent native endpoint")
	// The Windows requester hosts the native coordinator. The Mac serves the test payload.
	p, err := f.Start(setup, !host, session[:32], session[32:], func(c context.Context) (net.Conn, error) {
		conn, err := open(c, -1)
		if err != nil {
			log.Println("Coordinator transport:", err)
		} else {
			log.Print("Coordinator transport connected")
		}
		return conn, err
	})
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	defer p.Close()
	log.Print("Native endpoint started")
	if d, ok := p.(easytier.Reporter); ok {
		end := make(chan struct{})
		defer close(end)
		go func() {
			tick := time.NewTicker(4 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-end:
					return
				case <-setup.Done():
					return
				case <-tick.C:
					state := d.Diagnostics()
					log.Printf("coordination=%s join=%s attempts=%d", state.Coordinator, state.Join, state.Attempts)
				}
			}
		}()
	}
	guard := context.AfterFunc(setup, p.Close)
	defer guard()
	var native, lx streams
	defer func() { native.close(); lx.close() }()
	for i := range lanes {
		log.Printf("Opening native stream %d", i)
		native[i], err = channel(setup, p, i)
		if err != nil {
			return fmt.Errorf("native lane %d: %w", i, err)
		}
		if i == 0 {
			log.Println("Native", p.(easytier.StartupReporter).Startup().Summary())
		}
		lx[i], err = open(setup, i)
		if err != nil {
			return fmt.Errorf("LinkX lane %d: %w", i, err)
		}
	}
	if !guard() {
		return setup.Err()
	}
	stop()
	abort := context.AfterFunc(ctx, func() { native.close(); lx.close() })
	defer abort()
	for _, s := range []streams{native, lx} {
		err = together(s, lanes, func(i int, c net.Conn) error {
			c.SetDeadline(time.Now().Add(20 * time.Second))
			warm := make([]byte, 16<<10)
			if host {
				rand.Read(warm)
				warm[0] = byte(i)
				if e := send(c, warm); e != nil {
					return e
				}
				b := make([]byte, len(warm))
				if e := recv(c, b); e != nil {
					return e
				}
				if !bytes.Equal(b, warm) {
					return errors.New("warmup mismatch")
				}
				return nil
			}
			if e := recv(c, warm); e != nil {
				return e
			}
			if warm[0] != byte(i) {
				return errors.New("lane mismatch")
			}
			return send(c, warm)
		})
		if err != nil {
			return fmt.Errorf("warmup: %w", err)
		}
	}
	log.Print("Ready: 4 EasyTier streams and 4 LinkX TCP connections")
	payload := make([]byte, total)
	echo := make([]byte, total)
	for j, test := range schedule {
		s := native
		if test.mode == "LX" {
			s = lx
		}
		for _, group := range []streams{native, lx} {
			for _, c := range group {
				c.SetDeadline(time.Now().Add(150 * time.Second))
			}
		}
		if host {
			rand.Read(payload)
		}
		n := test.n
		part := total / n
		log.Printf("Stage %d/8 %s x%d", j+1, test.mode, n)
		if host {
			err = send(s[0], []byte{byte(j)})
		} else {
			err = expect(s[0], byte(j))
		}
		if err != nil {
			return fmt.Errorf("sync: %w", err)
		}
		start := time.Now()
		err = together(s, n, func(i int, c net.Conn) error {
			b := payload[i*part : (i+1)*part]
			if host {
				if e := expect(c, byte(j+10)); e != nil {
					return e
				}
				return send(c, b)
			}
			if e := send(c, []byte{byte(j + 10)}); e != nil {
				return e
			}
			return recv(c, b)
		})
		if err != nil {
			return fmt.Errorf("down: %w", err)
		}
		mid := time.Now()
		err = together(s, n, func(i int, c net.Conn) error {
			b := payload[i*part : (i+1)*part]
			if host {
				v := echo[i*part : (i+1)*part]
				if e := recv(c, v); e != nil {
					return e
				}
				if !bytes.Equal(v, b) {
					return errors.New("data mismatch")
				}
				return send(c, []byte{byte(j + 20)})
			}
			if e := send(c, b); e != nil {
				return e
			}
			return expect(c, byte(j+20))
		})
		if err != nil {
			return fmt.Errorf("up: %w", err)
		}
		end := time.Now()
		var timing [16]byte
		if host {
			err = recv(s[0], timing[:])
		} else {
			binary.BigEndian.PutUint64(timing[:8], uint64(mid.Sub(start)))
			binary.BigEndian.PutUint64(timing[8:], uint64(end.Sub(mid)))
			err = send(s[0], timing[:])
		}
		if err != nil {
			return err
		}
		down := time.Duration(binary.BigEndian.Uint64(timing[:8]))
		up := time.Duration(binary.BigEndian.Uint64(timing[8:]))
		if down <= 0 || up <= 0 || down+up > 150*time.Second || down > 150*time.Second || up > 150*time.Second {
			return errors.New("bad timing")
		}
		log.Printf("RESULT %d %s n=%d bytes=%d down_ms=%.2f up_ms=%.2f down=%.2f up=%.2f Mbps verified", j+1, test.mode, n, total, float64(down)/1e6, float64(up)/1e6, total*8e-6/down.Seconds(), total*8e-6/up.Seconds())
		if host {
			err = send(s[0], []byte{byte(j + 30)})
		} else {
			err = expect(s[0], byte(j+30))
		}
		if err != nil {
			return err
		}
		time.Sleep(150 * time.Millisecond)
	}
	log.Print("DONE 8/8 verified")
	return nil
}

type server struct {
	factory easytier.Factory
	ip      string
	mu      sync.Mutex
	session string
	queue   [lanes + 1]chan net.Conn
	done    chan error
}

func take(w http.ResponseWriter) (net.Conn, error) {
	c, b, e := w.(http.Hijacker).Hijack()
	if e != nil {
		return nil, e
	}
	if b.Reader.Buffered() > 0 {
		c.Close()
		return nil, errors.New("unexpected data")
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	_, e = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: linkx-bench\r\n\r\n")
	if e != nil {
		c.Close()
		return nil, e
	}
	return c, nil
}
func (s *server) handle(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if (ip != s.ip && ip != "127.0.0.1") || r.Header.Get("Origin") != "" {
		http.Error(w, "local only", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Path {
	case "/health":
		fmt.Fprint(w, "ok")
		return
	case "/", "/LinkX-Compare3.zip":
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "method", 405)
			return
		}
		w.Header().Set("Content-Disposition", "attachment; filename=LinkX-Compare3.zip")
		http.ServeFile(w, r, "LinkX-Compare3.zip")
		return
	}
	if r.Method != "POST" || r.Header.Get("X-LinkX-Bench") != version || r.ContentLength != 0 {
		http.Error(w, "invalid", 400)
		return
	}
	s.mu.Lock()
	if r.URL.Path == "/session" {
		if s.session != "" {
			s.mu.Unlock()
			http.Error(w, "already running", 409)
			return
		}
		c, e := take(w)
		if e != nil {
			s.mu.Unlock()
			return
		}
		defer c.Close()
		session := randomID() + randomID()
		if send(c, []byte(session)) != nil || expect(c, 75) != nil {
			s.mu.Unlock()
			return
		}
		c.SetDeadline(time.Time{})
		s.session = session
		for i := range s.queue {
			s.queue[i] = make(chan net.Conn)
		}
		s.mu.Unlock()
		log.Print("Session confirmed, coordinator socket ready")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		first := true
		err := run(ctx, true, s.factory, session, func(cx context.Context, i int) (net.Conn, error) {
			if i < 0 && first {
				first = false
				return c, nil
			}
			select {
			case conn := <-s.queue[i+1]:
				return conn, nil
			case <-cx.Done():
				return nil, cx.Err()
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		if err != nil {
			log.Println("aborted:", err)
		}
		s.done <- err
		return
	}
	valid := s.session != "" && r.Header.Get("X-Session") == s.session
	s.mu.Unlock()
	if !valid {
		http.Error(w, "session", 403)
		return
	}
	for i, q := range s.queue {
		if r.URL.Path != fmt.Sprintf("/lane/%d", i) {
			continue
		}
		c, e := take(w)
		if e != nil {
			return
		}
		c.SetDeadline(time.Time{})
		log.Printf("Received connection %d", i)
		select {
		case q <- c:
		case <-time.After(16 * time.Second):
			c.Close()
		}
		return
	}
	http.NotFound(w, r)
}
func dial(ctx context.Context, addr, path, session string) (net.Conn, error) {
	conn, e := (&net.Dialer{Timeout: 12 * time.Second}).DialContext(ctx, "tcp4", addr)
	if e != nil {
		return nil, e
	}
	conn.SetDeadline(time.Now().Add(12 * time.Second))
	_, e = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nX-LinkX-Bench: %s\r\nX-Session: %s\r\nContent-Length: 0\r\nConnection: Upgrade\r\nUpgrade: linkx-bench\r\n\r\n", path, addr, version, session)
	if e != nil {
		conn.Close()
		return nil, e
	}
	b := bufio.NewReader(conn)
	resp, e := http.ReadResponse(b, &http.Request{Method: "POST"})
	if e != nil {
		conn.Close()
		return nil, fmt.Errorf("handshake: %w", e)
	}
	if resp.StatusCode != 101 {
		conn.Close()
		return nil, fmt.Errorf("handshake: %s", resp.Status)
	}
	return &buffered{conn, b}, nil
}
func client(ctx context.Context, f easytier.Factory, addr string) error {
	c, e := dial(ctx, addr, "/session", "")
	if e != nil {
		return e
	}
	defer c.Close()
	var v [64]byte
	if e = recv(c, v[:]); e != nil {
		return e
	}
	if e = send(c, []byte{75}); e != nil {
		return e
	}
	c.SetDeadline(time.Time{})
	log.Print("Session confirmed, coordinator socket ready")
	first := true
	return run(ctx, false, f, string(v[:]), func(cx context.Context, i int) (net.Conn, error) {
		if i < 0 && first {
			first = false
			return c, nil
		}
		conn, e := dial(cx, addr, fmt.Sprintf("/lane/%d", i+1), string(v[:]))
		if e == nil {
			conn.SetDeadline(time.Time{})
		}
		return conn, e
	})
}

type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (c *buffered) Read(b []byte) (int, error) { return c.r.Read(b) }
func main() {
	if target == "" {
		log.Fatal("missing test address")
	}
	f := easytier.Bundled()
	if f == nil {
		log.Fatal("Extract the full ZIP first. Native component is missing or invalid.")
	}
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		log.Print("LinkX comparison: keep LinkX connected and leave this window open.")
		e := client(ctx, f, target)
		if e != nil {
			log.Println("ERROR:", e)
		}
		fmt.Println("Press Enter to close.")
		bufio.NewReader(os.Stdin).ReadString('\n')
		if e != nil {
			cancel()
			os.Exit(1)
		}
		return
	}
	ip, port, _ := net.SplitHostPort(target)
	a, err := net.Listen("tcp4", target)
	if err != nil {
		log.Fatal(err)
	}
	b, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		log.Fatal(err)
	}
	s := &server{factory: f, ip: ip, done: make(chan error, 1)}
	h := &http.Server{Handler: http.HandlerFunc(s.handle), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second}
	log.Print("Ready for one comparison")
	go func() { log.Fatal(h.Serve(b)) }()
	log.Fatal(h.Serve(a))
}
