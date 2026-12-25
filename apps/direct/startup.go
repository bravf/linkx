package main

import (
	"context"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

// This session-level attribute is covered by the authenticated offer/answer.
// Only endpoints with the secondary direct transport can negotiate it.
const fastAttribute = "a=x-linkx-fast-start:1\r\n"

func advertiseFastStart(desc *webrtc.SessionDescription) {
	desc.SDP = strings.Replace(desc.SDP, "\nm=application ", "\n"+fastAttribute+"m=application ", 1)
}

func supportsFastStart(sdp string) bool {
	return strings.Count(sdp, "\n"+fastAttribute) == 1
}

// The opened data channel always has priority. Only cut short a *pending*
// ICE search when the cloud socket is actually available and the second
// direct engine is supported. Never shorten DTLS or the relay handshake.
func awaitInitialPath(ctx context.Context, opened <-chan channel, failed, relayReady <-chan struct{},
	limit time.Duration, host, fast bool, state func() webrtc.ICEConnectionState) (channel, error) {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	var early <-chan time.Time
	if fast {
		delay := 420 * time.Millisecond
		if host {
			delay = 260 * time.Millisecond
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		early = timer.C
	}
	var eligible <-chan struct{}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case c := <-opened:
			return c, nil
		case <-failed:
			return nil, nil
		case <-early:
			early = nil
			eligible = relayReady
			continue
		case <-eligible:
			eligible = nil
			switch state() {
			case webrtc.ICEConnectionStateChecking, webrtc.ICEConnectionStateNew:
			default:
				continue
			}
		case <-deadline.C:
		}
		select {
		case c := <-opened:
			return c, nil
		default:
			return nil, nil
		}
	}
}
