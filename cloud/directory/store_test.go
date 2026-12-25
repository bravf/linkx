package directory

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type actor struct {
	card Card
	key  ed25519.PrivateKey
	seq  uint64
}

func (a *actor) sign(q Command, now time.Time) Command {
	a.seq++
	q.Self = a.card
	q.Seq = a.seq
	q.At = now.Unix()
	q.Sign(a.key)
	return q
}
func TestDirectory(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "directory.json")
	load := func() *Store {
		s, e := New(path)
		if e != nil {
			t.Fatal(e)
		}
		s.now = func() time.Time { return now }
		return s
	}
	store := load()
	call := func(q Command, code int) Response {
		t.Helper()
		body, _ := json.Marshal(q)
		w := httptest.NewRecorder()
		store.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/devices", bytes.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s: expected %d, got %d", q.Action, code, w.Code)
		}
		var v Response
		if w.Code != 400 && json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal("bad response")
		}
		return v
	}
	actorFor := func() *actor {
		pub, key, _ := ed25519.GenerateKey(rand.Reader)
		a := &actor{card: Card{ID: Encode(pub[:24]), Name: "电脑", Verify: Encode(pub), Box: Encode(pub)}, key: key}
		q := a.sign(Command{Action: "sync"}, now)
		n := call(q, 200).Number
		if !ValidNumber(n) || call(q, 200).Number != n {
			t.Fatal("unstable identity")
		}
		a.card.Number = n
		return a
	}
	a, b, c := actorFor(), actorFor(), actorFor()
	if a.card.Number == b.card.Number {
		t.Fatal("duplicate")
	}
	q := a.sign(Command{Action: "sync"}, now)
	q.Self.Number = b.card.Number
	call(q, 400)
	q.Sign(a.key)
	call(q, 409)
	send := a.sign(Command{Action: "send", ID: Encode(make([]byte, 24)), Target: b.card.Number, Binding: b.card.Binding(), Sealed: strings.Repeat("a", 256)}, now)
	call(send, 200)
	store = load()
	call(send, 409)
	if len(call(c.sign(Command{Action: "sync"}, now), 200).Items) != 0 {
		t.Fatal("unexpected application")
	}
	accept := Command{Action: "approve", ID: send.ID, Binding: send.Signature}
	call(c.sign(accept, now), 409)
	call(a.sign(accept, now), 409)
	now = now.Add(Lifetime - time.Second)
	if len(call(b.sign(Command{Action: "sync"}, now), 200).Items) != 1 {
		t.Fatal("early expiry")
	}
	now = now.Add(time.Second)
	call(b.sign(accept, now), 409)
	if len(call(b.sign(Command{Action: "sync"}, now), 200).Items) != 0 {
		t.Fatal("late expiry")
	}
	if got := call(a.sign(Command{Action: "sync"}, now), 200).Items; len(got) != 1 || got[0].Status != "expired" {
		t.Fatal("no expiry notice")
	}
	now = now.Add(8 * 24 * time.Hour)
	if len(call(a.sign(Command{Action: "sync"}, now), 200).Items) != 0 {
		t.Fatal("not cleaned")
	}
	if !ValidText(strings.Repeat("🌈", 50), 50) || ValidText(strings.Repeat("字", 51), 50) || ValidText("a\nb", 50) {
		t.Fatal("message validation")
	}
}
