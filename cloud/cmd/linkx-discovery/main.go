package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"linkx.local/cloud/directory"
	"linkx.local/cloud/internal/signaling"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:38460", "loopback HTTP listen address")
	dir := flag.String("state", os.Getenv("STATE_DIRECTORY"), "persistent directory for device registrations and pending requests")
	flag.Parse()
	mux, err := handler(*dir)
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
	mux := http.NewServeMux()
	mux.Handle("/", signaling.NewRegistry())
	if dir != "" {
		store, e := directory.New(filepath.Join(dir, "devices.json"))
		if e != nil {
			return nil, e
		}
		mux.Handle("/api/v1/devices", store)
	}
	return mux, nil
}
