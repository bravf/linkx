package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"linkx.local/cloud/directory"
)

func TestDeploymentMux(t *testing.T) {
	root := t.TempDir()
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	q := directory.Command{Action: "sync", Self: directory.Card{ID: directory.Encode(pub[:24]), Name: "新设备", Verify: directory.Encode(pub), Box: directory.Encode(pub)}, At: time.Now().Unix()}
	q.Sign(key)
	data, _ := json.Marshal(q)
	var number string
	for range 2 {
		mux, err := handler(root)
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]int{"/api/v1/devices": 405, "/api/v1/health": 200, "/api/v1/relay": 404, "/api/v1/pairs": 404} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != want {
				t.Fatalf("%s: %d", path, w.Code)
			}
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/devices", bytes.NewReader(data)))
		var v directory.Response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || !directory.ValidNumber(v.Number) || number != "" && number != v.Number {
			t.Fatal("registration not durable")
		}
		number = v.Number
	}
}
