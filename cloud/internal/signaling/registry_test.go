package signaling

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func makeCode(id, kind string, until time.Time) string {
	var body bytes.Buffer
	w := zlib.NewWriter(&body)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": id, "until": until.Unix(),
		"desc": map[string]string{"type": kind, "sdp": "opaque"},
	})
	_ = w.Close()
	return codePrefix + base64.RawURLEncoding.EncodeToString(body.Bytes())
}

func TestRegistryPairLifecycle(t *testing.T) {
	reg := NewRegistry()
	id := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	until := time.Now().Add(4 * time.Minute).Truncate(time.Second)
	offer := makeCode(id, "offer", until)
	answer := makeCode(id, "answer", until)
	create := httptest.NewRequest(http.MethodPost, apiPrefix+"/pairs/"+id, bytes.NewBufferString(fmt.Sprintf(`{"code":%q}`, offer)))
	created := httptest.NewRecorder()
	reg.ServeHTTP(created, create)
	if created.Code != http.StatusCreated {
		t.Fatalf("create returned %d: %s", created.Code, created.Body.String())
	}
	getOffer := httptest.NewRecorder()
	reg.ServeHTTP(getOffer, httptest.NewRequest(http.MethodGet, apiPrefix+"/pairs/"+id+"/offer", nil))
	if getOffer.Code != http.StatusOK || !bytes.Contains(getOffer.Body.Bytes(), []byte(offer)) {
		t.Fatalf("offer retrieval returned %d: %s", getOffer.Code, getOffer.Body.String())
	}
	putAnswer := httptest.NewRequest(http.MethodPut, apiPrefix+"/pairs/"+id+"/answer", bytes.NewBufferString(fmt.Sprintf(`{"code":%q}`, answer)))
	put := httptest.NewRecorder()
	reg.ServeHTTP(put, putAnswer)
	if put.Code != http.StatusNoContent {
		t.Fatalf("answer put returned %d: %s", put.Code, put.Body.String())
	}
	getAnswer := httptest.NewRecorder()
	reg.ServeHTTP(getAnswer, httptest.NewRequest(http.MethodGet, apiPrefix+"/pairs/"+id+"/answer", nil))
	if getAnswer.Code != http.StatusOK || !bytes.Contains(getAnswer.Body.Bytes(), []byte(answer)) {
		t.Fatalf("answer retrieval returned %d: %s", getAnswer.Code, getAnswer.Body.String())
	}
	duplicate := httptest.NewRecorder()
	reg.ServeHTTP(duplicate, httptest.NewRequest(http.MethodPut, apiPrefix+"/pairs/"+id+"/answer", bytes.NewBufferString(fmt.Sprintf(`{"code":%q}`, answer))))
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate answer returned %d", duplicate.Code)
	}
	reg.delete(id)
	if _, ok := reg.get(id, "offer", time.Now()); ok {
		t.Fatal("deleted offer remains available")
	}
}

func TestRegistryRejectsMismatchedAndExpiredCodes(t *testing.T) {
	reg := NewRegistry()
	id := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	wrongID := "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEB"
	until := time.Now().Add(4 * time.Minute).Truncate(time.Second)
	for name, code := range map[string]string{
		"wrong id":   makeCode(wrongID, "offer", until),
		"wrong role": makeCode(id, "answer", until),
		"expired":    makeCode(id, "offer", time.Now().Add(-time.Minute)),
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, apiPrefix+"/pairs/"+id, bytes.NewBufferString(fmt.Sprintf(`{"code":%q}`, code)))
			rec := httptest.NewRecorder()
			reg.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("got %d, want 400", rec.Code)
			}
		})
	}
}

func TestRegistryDoesNotReturnExpiredPair(t *testing.T) {
	reg := NewRegistry()
	id := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	until := time.Now().Add(time.Second).Truncate(time.Second)
	if until.Before(time.Now()) {
		until = time.Now().Add(2 * time.Second).Truncate(time.Second)
	}
	if got := reg.create(id, makeCode(id, "offer", until), time.Now()); got != http.StatusCreated {
		t.Fatalf("create returned %d", got)
	}
	reg.mu.Lock()
	p := reg.pairs[id]
	p.expires = time.Now().Add(-time.Second)
	reg.pairs[id] = p
	reg.mu.Unlock()
	if _, ok := reg.get(id, "offer", time.Now()); ok {
		t.Fatal("expired offer remains available")
	}
}

func TestHealthNoStore(t *testing.T) {
	reg := NewRegistry()
	rec := httptest.NewRecorder()
	reg.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, apiPrefix+"/health", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected health response: %d %#v", rec.Code, rec.Header())
	}
}
