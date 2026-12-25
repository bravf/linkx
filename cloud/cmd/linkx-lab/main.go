// linkx-lab is a bounded two-host connectivity check. It exposes no LAN access.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"

	"linkx.local/cloud/internal/discovery"
	"linkx.local/cloud/internal/identity"
)

const probePath = "/v1/test/roundtrip"
const size = 256 << 10

type lab struct {
	dir, keyDir, control    string
	ip                      netip.Addr
	discoveryPort, peerPort uint16
}

func main() {
	mode := flag.String("mode", "", "keygen, discovery, peer, lookup or probe")
	role := flag.String("role", "", "identity for keygen")
	dir := flag.String("dir", ".", "certificate directory")
	ip := flag.String("ip", "127.0.0.1", "expected test host IPv4")
	dp := flag.Uint("discovery", 38461, "discovery TCP port")
	pp := flag.Uint("peer", 38462, "test TCP port")
	control := flag.String("control", "", "test-only discovery endpoint override")
	flag.Parse()
	keyDir := os.Getenv("CREDENTIALS_DIRECTORY")
	if keyDir == "" {
		keyDir = *dir
	}
	addr, err := netip.ParseAddr(*ip)
	if err != nil || !addr.Is4() || addr.IsUnspecified() || addr.IsMulticast() ||
		*dp < 1024 || *dp > 65535 || *pp < 1024 || *pp > 65535 || *dp == *pp {
		log.Fatal("invalid test IP or ports")
	}
	l := lab{dir: *dir, keyDir: keyDir, ip: addr, discoveryPort: uint16(*dp), peerPort: uint16(*pp), control: *control}
	switch *mode {
	case "keygen":
		err = identity.Generate(*dir, *role)
	case "discovery":
		err = l.serve(identity.Discovery)
	case "peer":
		err = l.serve(identity.Peer)
	case "lookup":
		err = l.lookup(os.Stdout)
	case "probe":
		err = l.probe(os.Stdin)
	default:
		err = errors.New("unknown mode")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func httpClient(c *tls.Config) *http.Client {
	return &http.Client{Transport: &http.Transport{TLSClientConfig: c, DisableKeepAlives: true, Proxy: nil},
		Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (l lab) serve(role string) error {
	port := l.discoveryPort
	var handler http.Handler = &discovery.Registry{PublicIP: l.ip}
	trusted := []string{identity.Mac, identity.Peer}
	if role == identity.Peer {
		port = l.peerPort
		handler = http.HandlerFunc(respond)
		trusted = []string{identity.Mac}
	}
	cfg, err := identity.Config(l.dir, l.keyDir, role, true, trusted...)
	if err != nil {
		return err
	}
	bind := netip.IPv4Unspecified()
	if l.ip.IsLoopback() || (role == identity.Discovery && l.control != "") {
		bind = netip.MustParseAddr("127.0.0.1")
	}
	listener, err := net.Listen("tcp4", netip.AddrPortFrom(bind, port).String())
	if err != nil {
		return err
	}
	defer listener.Close()
	if role == identity.Peer {
		if err = l.register(); err != nil {
			return fmt.Errorf("advertise: %w", err)
		}
	}
	server := http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 8 * time.Second,
		WriteTimeout: 8 * time.Second, IdleTimeout: 8 * time.Second, MaxHeaderBytes: 8192, TLSConfig: cfg}
	log.Print(role, " ready")
	return server.ServeTLS(listener, "", "")
}

func (l lab) register() error {
	cfg, err := identity.Config(l.dir, l.keyDir, identity.Peer, false, identity.Discovery)
	if err != nil {
		return err
	}
	endpoint := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), l.discoveryPort)
	req, err := http.NewRequest(http.MethodPut, "https://"+endpoint.String()+discovery.Path,
		bytes.NewBufferString(fmt.Sprint(l.peerPort)))
	if err != nil {
		return err
	}
	res, err := httpClient(cfg).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("registration: %s", res.Status)
	}
	log.Print("peer advertisement accepted by discovery service")
	return nil
}

func (l lab) lookup(out io.Writer) error {
	cfg, err := identity.Config(l.dir, l.keyDir, identity.Mac, false, identity.Discovery)
	if err != nil {
		return err
	}
	endpoint := netip.AddrPortFrom(l.ip, l.discoveryPort)
	if l.control != "" {
		var err error
		endpoint, err = netip.ParseAddrPort(l.control)
		if err != nil {
			return err
		}
	}
	client := httpClient(cfg)
	url := "https://" + endpoint.String() + discovery.Path
	// The Mac can read a paired advertisement but cannot replace it.
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewBufferString("12345"))
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		return fmt.Errorf("expected write denial, got %s", res.Status)
	}
	res, err = client.Get(url)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("discovery: %s", res.Status)
	}
	lease, err := l.decode(res.Body)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(lease)
}

func (l lab) decode(in io.Reader) (discovery.Lease, error) {
	var lease discovery.Lease
	body, err := io.ReadAll(io.LimitReader(in, 1025))
	if err != nil {
		return lease, err
	}
	if len(body) > 1024 || json.Unmarshal(body, &lease) != nil || !lease.Valid(l.ip, time.Now()) ||
		lease.Endpoint.Port() == l.discoveryPort {
		return lease, errors.New("invalid or expired peer advertisement")
	}
	return lease, nil
}

// The peer accepts a single fixed operation. It cannot open other connections,
// proxy requests, execute commands, or read files on the test host.
func respond(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost || req.URL.Path != probePath || req.URL.RawQuery != "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if req.ContentLength != size {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, size))
	if err != nil || len(data) != size {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

func (l lab) probe(in io.Reader) error {
	lease, err := l.decode(in)
	if err != nil {
		return err
	}
	cfg, err := identity.Config(l.dir, l.keyDir, identity.Mac, false, identity.Peer)
	if err != nil {
		return err
	}
	url := "https://" + lease.Endpoint.String()
	client := httpClient(cfg)
	res, err := client.Get(url + "/v1/test/unshared")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		return errors.New("unexpected access to unshared path")
	}
	fmt.Println("PASS unshared operation denied (403)")
	for i := 1; i <= 3; i++ {
		if !lease.Valid(l.ip, time.Now()) {
			return errors.New("lease expired")
		}
		buf := make([]byte, size)
		if _, err = rand.Read(buf); err != nil {
			return err
		}
		started := time.Now()
		res, err = client.Post(url+probePath, "application/octet-stream", bytes.NewReader(buf))
		if err != nil {
			return err
		}
		received, err := io.ReadAll(io.LimitReader(res.Body, size+1))
		res.Body.Close()
		if err != nil {
			return err
		}
		if res.StatusCode != http.StatusOK || res.TLS == nil || res.TLS.Version != tls.VersionTLS13 ||
			len(res.TLS.VerifiedChains) == 0 || !bytes.Equal(buf, received) {
			return errors.New("direct data check failed")
		}
		fmt.Printf("PASS direct TLS1.3 #%d, %d bytes each direction, %s\n", i, size, time.Since(started).Round(time.Millisecond))
	}
	return nil
}
