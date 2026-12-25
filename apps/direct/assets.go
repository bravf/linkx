package main

import (
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Observe a single outstanding HTTP/1.1 GET without ever delaying forwarding.
// Only the static response body can be compressed. Ambiguity permanently
// disables inspection for this stream. No cross-frame compression dictionary.
type assetObserver struct {
	mu                                sync.Mutex
	off, pending, candidate, eligible bool
	header                            []byte
	remaining                         int64
}

const headerLimit = 16384

func (o *assetObserver) disable() {
	o.off = true
	o.header = nil
}

// Collect at most the header, even if a frame also contains a body.
func (o *assetObserver) head(p []byte, prefix string) (string, textproto.MIMEHeader, int) {
	old := len(o.header)
	if old == 0 && !bytes.HasPrefix(p, []byte(prefix)[:min(len(p), len(prefix))]) {
		o.disable()
		return "", nil, 0
	}
	raw := p[:min(len(p), headerLimit-old)]
	if old > 0 {
		raw = append(o.header, raw...)
	}
	i := bytes.Index(raw[max(0, old-3):], []byte("\r\n\r\n"))
	if i < 0 {
		if len(raw) == headerLimit {
			o.disable()
		} else if old == 0 {
			o.header = bytes.Clone(raw)
		} else {
			o.header = raw
		}
		return "", nil, 0
	}
	end := max(0, old-3) + i + 4
	raw = raw[:end]
	o.header = nil
	first, tail, _ := bytes.Cut(raw, []byte("\r\n"))
	if !bytes.HasPrefix(first, []byte(prefix)) || bytes.ContainsAny(first, "\r\n") ||
		bytes.Contains(tail, []byte("\r\n ")) || bytes.Contains(tail, []byte("\r\n\t")) {
		o.disable()
		return "", nil, 0
	}
	for line := range bytes.SplitSeq(tail, []byte("\r\n")) {
		if bytes.ContainsAny(line, "\n\r") {
			o.disable()
			return "", nil, 0
		}
	}
	h, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(tail))).ReadMIMEHeader()
	if err != nil || h["Transfer-Encoding"] != nil || h["Upgrade"] != nil || len(h["Content-Length"]) > 1 {
		o.disable()
		return "", nil, 0
	}
	return string(first), h, end - old
}

func (o *assetObserver) request(p []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.off {
		return
	}
	if o.pending {
		o.disable()
		return
	}
	first, h, n := o.head(p, "GET /")
	if h == nil {
		return
	}
	fields := strings.Split(first, " ")
	if n != len(p) || len(fields) != 3 || fields[2] != "HTTP/1.1" || h["Content-Length"] != nil {
		o.disable()
		return
	}
	path, _, _ := strings.Cut(fields[1], "?")
	o.pending = true
	o.candidate = (strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs") || strings.HasSuffix(path, ".css")) &&
		h["Authorization"] == nil && h["Proxy-Authorization"] == nil && h["Cookie"] == nil && h["Range"] == nil &&
		!strings.Contains(strings.ToLower(strings.Join(h.Values("Cache-Control"), ",")), "no-transform")
}

func cacheableAsset(h textproto.MIMEHeader) bool {
	if h["Set-Cookie"] != nil || h["Content-Encoding"] != nil || h["Content-Range"] != nil || len(h["Content-Type"]) != 1 {
		return false
	}
	kind, _, _ := strings.Cut(strings.ToLower(h.Get("Content-Type")), ";")
	switch strings.TrimSpace(kind) {
	case "text/javascript", "application/javascript", "text/css":
	default:
		return false
	}
	ok := false
	for _, v := range strings.Split(strings.ToLower(strings.Join(h.Values("Cache-Control"), ",")), ",") {
		name, _, _ := strings.Cut(strings.TrimSpace(v), "=")
		switch strings.TrimSpace(name) {
		case "public", "immutable":
			ok = true
		case "private", "no-store", "no-cache", "no-transform":
			return false
		}
	}
	for _, v := range strings.Split(strings.ToLower(strings.Join(h.Values("Vary"), ",")), ",") {
		switch strings.TrimSpace(v) {
		case "", "origin", "accept-encoding":
		default:
			return false
		}
	}
	return ok
}

// Return the length of the uncompressed prefix, or len(p) for pass-through.
func (o *assetObserver) response(p []byte) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.off {
		return len(p)
	}
	if !o.pending {
		o.disable()
		return len(p)
	}
	prefix := 0
	if o.remaining == 0 {
		first, h, n := o.head(p, "HTTP/1.1 ")
		if h == nil {
			return len(p)
		}
		prefix = n
		if strings.HasPrefix(first, "HTTP/1.1 304 ") && n == len(p) {
			o.pending = false
			return len(p)
		}
		length, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
		if !strings.HasPrefix(first, "HTTP/1.1 200 ") || err != nil || length < 0 {
			o.disable()
			return len(p)
		}
		o.remaining = length
		o.eligible = o.candidate && cacheableAsset(h)
	}
	o.remaining -= int64(len(p) - prefix)
	if o.remaining < 0 {
		o.disable()
		return len(p)
	}
	if o.remaining == 0 {
		o.pending = false
	}
	if !o.eligible {
		return len(p)
	}
	return prefix
}

type assetWriter struct {
	buf bytes.Buffer
	w   *flate.Writer
}

var assetWriters = sync.Pool{New: func() any {
	a := new(assetWriter)
	a.w, _ = flate.NewWriter(&a.buf, flate.BestSpeed)
	return a
}}

// Bound simultaneous CPU and memory use. A busy compressor never queues a
// response or interferes with other service traffic.
var compressors = make(chan struct{}, 4)

type assetSender struct {
	channel
	observer assetObserver
	saved    *atomic.Int64
}

func (s *assetSender) Read(b []byte) (int, error) {
	n, e := s.channel.Read(b)
	if e == nil && n > 1 && b[0] == 1 {
		s.observer.request(b[1:n])
	}
	return n, e
}
func (s *assetSender) Write(b []byte) (int, error) {
	if len(b) < 2 || b[0] != 1 {
		return s.channel.Write(b)
	}
	pos := 1 + s.observer.response(b[1:])
	if len(b)-pos < 1024 {
		return s.channel.Write(b)
	}
	select {
	case compressors <- struct{}{}:
	default:
		return s.channel.Write(b)
	}
	a := assetWriters.Get().(*assetWriter)
	a.buf.Reset()
	a.buf.Write([]byte{2, byte((pos - 1) >> 8), byte(pos - 1)})
	a.buf.Write(b[1:pos])
	a.w.Reset(&a.buf)
	_, err := a.w.Write(b[pos:])
	if e := a.w.Close(); err == nil {
		err = e
	}
	<-compressors
	if err != nil || a.buf.Len() > len(b)-len(b)/10 {
		assetWriters.Put(a)
		return s.channel.Write(b)
	}
	// Release the encoder before blocking on a slow peer.
	frame := framePool.Get().(*[16384]byte)
	defer framePool.Put(frame)
	size := copy(frame[:], a.buf.Bytes())
	assetWriters.Put(a)
	nw, e := s.channel.Write(frame[:size])
	if e != nil {
		return 0, e
	}
	if nw != size {
		return 0, io.ErrShortWrite
	}
	s.saved.Add(int64(len(b) - size))
	return len(b), nil
}

type assetReceiver struct {
	channel
	saved *atomic.Int64
}

var assetReaders = sync.Pool{New: func() any { return flate.NewReader(bytes.NewReader(nil)) }}

func (r assetReceiver) Read(b []byte) (int, error) {
	n, e := r.channel.Read(b)
	if e != nil || n == 0 || b[0] != 2 {
		return n, e
	}
	if n < 4 || n > 16384 {
		return 0, io.ErrUnexpectedEOF
	}
	prefix := int(binary.BigEndian.Uint16(b[1:3]))
	if prefix >= n-3 {
		return 0, io.ErrUnexpectedEOF
	}
	tmp := wirePool.Get().(*[16386]byte)
	defer wirePool.Put(tmp)
	src := bytes.NewReader(b[3+prefix : n])
	z := assetReaders.Get().(io.ReadCloser)
	defer assetReaders.Put(z)
	if err := z.(flate.Resetter).Reset(src, nil); err != nil {
		return 0, err
	}
	count := 0
	var err error
	for count < 16384-prefix && err == nil {
		var got int
		got, err = z.Read(tmp[count : 16384-prefix])
		count += got
	}
	closeErr := z.Close()
	if err != io.EOF || count >= 16384-prefix || closeErr != nil || src.Len() != 0 || count < 1024 || count+1+prefix <= n || count+1+prefix > len(b) {
		return 0, io.ErrUnexpectedEOF
	}
	b[0] = 1
	copy(b[1:], b[3:3+prefix])
	copy(b[1+prefix:], tmp[:count])
	r.saved.Add(int64(count + 1 + prefix - n))
	return count + 1 + prefix, nil
}
