package main

import (
	"context"
	"errors"
	"github.com/pion/webrtc/v4"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestStartupSelection(t *testing.T) {
	const ms = time.Millisecond
	for _, c := range []struct {
		name                string
		host, fast          bool
		ready, opened, stop time.Duration
		state               webrtc.ICEConnectionState
		want                time.Duration
	}{
		{"host", true, true, 200 * ms, 0, 0, webrtc.ICEConnectionStateChecking, 260 * ms},
		{"guest", false, true, 200 * ms, 0, 0, webrtc.ICEConnectionStateChecking, 420 * ms},
		{"delayed cloud", true, true, 330 * ms, 0, 0, webrtc.ICEConnectionStateNew, 330 * ms},
		{"unavailable cloud", true, true, 0, 0, 0, webrtc.ICEConnectionStateChecking, 500 * ms},
		{"old peer", false, false, 200 * ms, 0, 0, webrtc.ICEConnectionStateChecking, 800 * ms},
		{"connected", true, true, 200 * ms, 420 * ms, 0, webrtc.ICEConnectionStateConnected, 420 * ms},
		{"completed", false, true, 200 * ms, 620 * ms, 0, webrtc.ICEConnectionStateCompleted, 620 * ms},
		{"LAN", false, true, 0, 25 * ms, 0, webrtc.ICEConnectionStateConnected, 25 * ms},
		{"cancel", true, true, 0, 0, 180 * ms, webrtc.ICEConnectionStateChecking, 180 * ms},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				ready := make(chan struct{})
				opened := make(chan channel, 1)
				a, b := net.Pipe()
				defer a.Close()
				defer b.Close()
				if c.ready != 0 {
					time.AfterFunc(c.ready, func() { close(ready) })
				}
				if c.opened != 0 {
					time.AfterFunc(c.opened, func() { opened <- a })
				}
				if c.stop != 0 {
					time.AfterFunc(c.stop, cancel)
				}
				start := time.Now()
				conn, err := awaitInitialPath(ctx, opened, nil, ready, iceWindow(c.host, true), c.host, c.fast, func() webrtc.ICEConnectionState { return c.state })
				if time.Since(start) != c.want || (conn == a) != (c.opened != 0) || errors.Is(err, context.Canceled) != (c.stop != 0) {
					t.Fatalf("elapsed %s, conn %v, err %v", time.Since(start), conn != nil, err)
				}
			})
		})
	}
}
func TestFastStartNegotiation(t *testing.T) {
	d := webrtc.SessionDescription{SDP: "v=0\r\nm=application 1 UDP/DTLS/SCTP webrtc-datachannel\r\n"}
	if _, err := advertiseRelay(&d); err != nil {
		t.Fatal(err)
	}
	before := signal{Description: d}
	if supportsFastStart(d.SDP) {
		t.Fatal("legacy offer")
	}
	advertiseFastStart(&d)
	if !supportsFastStart(d.SDP) || relayCert(d.SDP) == nil || supportsFastStart(d.SDP+d.SDP) {
		t.Fatal("attribute parsing")
	}
	if auth("test", before, "") == auth("test", signal{Description: d}, "") {
		t.Fatal("missing capability binding")
	}
}
func TestLongPollRetry(t *testing.T) {
	if retryDelay(false, errOfferPending, 3*time.Second) != 50*time.Millisecond || retryDelay(false, errOfferPending, 20*time.Millisecond) != time.Second || retryDelay(false, context.DeadlineExceeded, 3*time.Second) != time.Second || retryDelay(true, errOfferPending, 3*time.Second) != 300*time.Millisecond {
		t.Fatal("unexpected retry policy")
	}
}
