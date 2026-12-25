package main

import (
	"linkx.local/cloud/fabric"
	"log"
	"net/http"
	"time"
)

func main() {
	mux := http.NewServeMux()
	mux.Handle("/api/v1/seed", fabric.NewGateway(fabric.LocalRegistry("http://127.0.0.1:38462"), fabric.NativeCore("/usr/local/bin/linkx-easytier-core")))
	srv := &http.Server{Addr: "127.0.0.1:38461", Handler: mux, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	log.Fatal(srv.ListenAndServe())
}
