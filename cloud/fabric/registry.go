package fabric

import (
	"bytes"
	"encoding/json"
	"io"
	d "linkx.local/cloud/directory"
	"net/http"
	"time"
)

type lookup struct{ Number, ID string }

func PublicKeys(db Registry) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q lookup
		if r.Method != http.MethodPost || r.URL.Path != "/verify" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&q) != nil || !d.ValidNumber(q.Number) || d.Decode(q.ID, 24) == nil {
			w.WriteHeader(400)
			return
		}
		key, ok := db.Registered(q.Number, q.ID)
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(key))
	})
}

type LocalRegistry string

var keysClient = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 8}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (addr LocalRegistry) Registered(number, id string) (string, bool) {
	if !d.ValidNumber(number) || d.Decode(id, 24) == nil {
		return "", false
	}
	body, _ := json.Marshal(lookup{number, id})
	res, e := keysClient.Post(string(addr)+"/verify", "application/json", bytes.NewReader(body))
	if e != nil {
		return "", false
	}
	defer res.Body.Close()
	b, e := io.ReadAll(io.LimitReader(res.Body, 64))
	return string(b), e == nil && res.StatusCode == 200 && d.Decode(string(b), 32) != nil
}
