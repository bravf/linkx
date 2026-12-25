package signaling

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestRelayTickets(t *testing.T) {
	reg := NewRegistry()
	server := httptest.NewServer(reg)
	defer server.Close()
	id := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	expires := time.Now().Add(4 * time.Minute).Truncate(time.Second)
	issue := func(method, path, kind string) string {
		r := httptest.NewRequest(method, apiPrefix+"/pairs/"+id+path, bytes.NewBufferString(fmt.Sprintf(`{"code":%q}`, makeCode(id, kind, expires))))
		r.Header.Set("LinkX-Relay", "1")
		w := httptest.NewRecorder()
		reg.ServeHTTP(w, r)
		token := w.Header().Get(ticketHeader)
		if w.Code >= 300 || token == "" {
			t.Fatal("missing ticket")
		}
		return token
	}
	host := issue("POST", "", "offer")
	guest := issue("PUT", "/answer", "answer")
	if host == guest {
		t.Fatal("shared ticket")
	}
	for _, path := range []string{"offer", "answer"} {
		w := httptest.NewRecorder()
		reg.ServeHTTP(w, httptest.NewRequest("GET", apiPrefix+"/pairs/"+id+"/"+path, nil))
		if w.Header().Get(ticketHeader) != "" || bytes.Contains(w.Body.Bytes(), []byte(host)) || bytes.Contains(w.Body.Bytes(), []byte(guest)) {
			t.Fatal("ticket in public response")
		}
	}
	reg.delete(id)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	dial := func(tok string, allowed bool) *websocket.Conn {
		c, resp, err := websocket.Dial(ctx, server.URL+apiPrefix+"/relay", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}})
		if allowed != (err == nil) || (!allowed && (resp == nil || resp.StatusCode != 403)) {
			t.Fatal("incorrect ticket result", err)
		}
		return c
	}
	dial("invalid", false)
	a := dial(host, true)
	defer a.CloseNow()
	dial(host, false)
	b := dial(guest, true)
	defer b.CloseNow()
	dial(guest, false)
	for i := 0; i < 2; i++ {
		data := bytes.Repeat([]byte{byte(i + 1)}, 16384)
		if e := a.Write(ctx, websocket.MessageBinary, data); e != nil {
			t.Fatal(e)
		}
		kind, p, e := b.Read(ctx)
		if e != nil || kind != websocket.MessageBinary || !bytes.Equal(p, data) {
			t.Fatal("bad transfer", e)
		}
		a, b = b, a
	}
	expired := reg.hub.match("expired", time.Now().Add(-2*time.Minute))
	dial(expired, false)
}
func TestRelayDesktopIntegration(t *testing.T) {
	if os.Getenv("LINKX_INTEGRATION") != "1" {
		t.Skip("opt in to run the desktop integration test")
	}
	srv := httptest.NewServer(NewRegistry())
	defer srv.Close()
	cmd := exec.Command("go", "test", "-race", "-timeout", "140s", "-count=1", "-v", "-run", "^TestRelayFallback$", ".")
	if os.Getenv("LINKX_TEST_ET_LIBRARY") != "" {
		cmd = exec.Command("go", "test", "-tags=linkx_et_test", "-race", "-timeout", "170s", "-count=1", "-v", "-run", "^TestNativeRelayUpgrade$", ".")
	}
	cmd.Dir = "../../../apps/direct"
	cmd.Env = append(os.Environ(), "LINKX_TEST_LOCAL="+srv.URL)
	b, e := cmd.CombinedOutput()
	t.Log(string(b))
	if e != nil {
		t.Fatal(e)
	}
}
