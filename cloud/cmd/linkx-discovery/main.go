package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"linkx.local/cloud/directory"
	"linkx.local/cloud/fabric"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:38460", "loopback HTTP listen address")
	dir := flag.String("state", os.Getenv("STATE_DIRECTORY"), "persistent directory for device registrations and pending requests")
	flag.Parse()
	store, err := directory.New(filepath.Join(*dir, "devices.json"))
	if *dir == "" || err != nil {
		log.Fatal("device directory unavailable")
	}
	// This endpoint is loopback only. The seed process never opens the
	// directory file or receives device names, requests or private keys.
	go func() {
		keys := &http.Server{Addr: "127.0.0.1:38462", Handler: fabric.PublicKeys(store), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 4 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
		log.Fatal(keys.ListenAndServe())
	}()
	mux, err := routes(store)
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       10 * time.Second,
		MaxHeaderBytes:    8192,
	}
	log.Printf("LinkX discovery listening on %s", *addr)
	log.Fatal(server.ListenAndServe())
}

func handler(dir string) (http.Handler, error) {
	store, e := directory.New(filepath.Join(dir, "devices.json"))
	if e != nil {
		return nil, e
	}
	return routes(store)
}
func routes(store *directory.Store) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok","protocol":"device-v5"}`))
	})
	mux.Handle("/api/v1/devices", store)
	mux.Handle("/api/v1/control", fabric.NewHub(store))
	return mux, nil
}
