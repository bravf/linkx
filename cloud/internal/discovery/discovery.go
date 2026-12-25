// Package discovery holds only the current advertised address of the paired
// lab peer. It has no data endpoint, dialer, proxy, or fallback transport.
package discovery

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"linkx.local/cloud/internal/identity"
)

const Path = "/v1/peers/peer"
const TTL = 90 * time.Second

type Lease struct {
	Endpoint netip.AddrPort `json:"endpoint"`
	Expires  time.Time      `json:"expires"`
}

func (l Lease) Valid(ip netip.Addr, now time.Time) bool {
	return l.Endpoint.IsValid() && l.Endpoint.Addr() == ip && l.Endpoint.Port() >= 1024 &&
		now.Before(l.Expires) && !l.Expires.After(now.Add(TTL+15*time.Second))
}

type Registry struct {
	PublicIP netip.Addr
	mu       sync.Mutex
	current  Lease
}

func (r *Registry) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if q.URL.Path != Path || q.URL.RawQuery != "" || q.TLS == nil || len(q.TLS.VerifiedChains) == 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	cert := q.TLS.VerifiedChains[0][0]
	switch {
	case q.Method == http.MethodPut && cert.VerifyHostname(identity.Name(identity.Peer)) == nil:
		var port uint16
		body := http.MaxBytesReader(w, q.Body, 16)
		dec := json.NewDecoder(body)
		if dec.Decode(&port) != nil || port < 1024 || dec.Decode(new(any)) != io.EOF {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		r.current = Lease{Endpoint: netip.AddrPortFrom(r.PublicIP, port), Expires: time.Now().UTC().Add(TTL)}
		r.mu.Unlock()
		log.Printf("peer advertisement accepted")
		w.WriteHeader(http.StatusNoContent)
	case q.Method == http.MethodGet && cert.VerifyHostname(identity.Name(identity.Mac)) == nil:
		r.mu.Lock()
		lease := r.current
		r.mu.Unlock()
		if !lease.Valid(r.PublicIP, time.Now()) {
			log.Printf("requested peer advertisement is missing or expired")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(lease)
	default:
		w.WriteHeader(http.StatusForbidden)
	}
}
