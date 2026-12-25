package main

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

const pairingTime = 5 * time.Minute
const shareTime = 30 * time.Minute
const prefix = "LX1."
const maxSignal = 32768

type signal struct {
	ID          string                    `json:"id"`
	Expires     int64                     `json:"until"`
	Remote      bool                      `json:"stun,omitempty"`
	Description webrtc.SessionDescription `json:"desc"`
	Tag         string                    `json:"tag,omitempty"`
}

func encode(v signal) (string, error) {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		_ = w.Close()
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b.Bytes()), nil
}

func randomID() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

var invalidCode = errors.New("连接信息校验失败，请检查两端版本和系统时间")

func decode(s string, want webrtc.SDPType) (signal, error) {
	s = strings.Join(strings.Fields(s), "")
	if !strings.HasPrefix(s, prefix) || len(s) > maxSignal {
		return signal{}, invalidCode
	}
	b, e := base64.RawURLEncoding.DecodeString(s[len(prefix):])
	if e != nil {
		return signal{}, invalidCode
	}
	r, e := zlib.NewReader(bytes.NewReader(b))
	if e != nil {
		return signal{}, invalidCode
	}
	defer r.Close()
	raw, e := io.ReadAll(io.LimitReader(r, maxSignal+1))
	var v signal
	if e != nil || len(raw) > maxSignal || json.Unmarshal(raw, &v) != nil || len(v.ID) != 32 || v.Description.Type != want {
		return signal{}, invalidCode
	}
	left := time.Until(time.Unix(v.Expires, 0))
	if left <= 0 || left > pairingTime+time.Minute {
		return signal{}, errors.New("连接信息已过期，请检查两台电脑的系统时间")
	}
	// Accept only a single data-only offer/answer from the companion app.
	sdp := v.Description.SDP
	if strings.Count(sdp, "\nm=") != 1 || !strings.Contains(sdp, "\nm=application ") ||
		!strings.Contains(sdp, " webrtc-datachannel") || strings.Count(sdp, "a=fingerprint:") != 1 ||
		!strings.Contains(sdp, "a=fingerprint:sha-256 ") || strings.Contains(sdp, " typ relay") ||
		strings.Count(sdp, "a=candidate:") > 64 || !strings.Contains(sdp, "a=candidate:") {
		return signal{}, invalidCode
	}
	return v, nil
}
