package main

import (
	"context"
	"testing"
)

func TestDesktopRolesAreIndependentAndPortable(t *testing.T) {
	d := &desktop{}
	hostCtx, hostCancel := context.WithCancel(context.Background())
	guestCtx, guestCancel := context.WithCancel(context.Background())
	d.host = &entry{id: 41, ctx: hostCtx, cancel: hostCancel}
	d.guest = &entry{id: 42, ctx: guestCtx, cancel: guestCancel}

	hostStopped := d.dispatch(request{Action: "stop", Side: "host", ID: 41})
	if hostStopped.Host != nil || hostStopped.Guest == nil || hostStopped.Guest.ID != 42 {
		t.Fatalf("stopping share disturbed independent access session: %#v", hostStopped)
	}
	guestStopped := d.dispatch(request{Action: "stop", Side: "guest", ID: 42})
	if guestStopped.Host != nil || guestStopped.Guest != nil {
		t.Fatalf("sessions did not stop independently: %#v", guestStopped)
	}
	if hostCtx.Err() == nil || guestCtx.Err() == nil {
		t.Fatal("stop must cancel each session")
	}
}

func TestDesktopRejectsWrongSessionAndInvalidInvite(t *testing.T) {
	d := &desktop{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.guest = &entry{id: 9, ctx: ctx, cancel: cancel}
	if response := d.dispatch(request{Action: "stop", Side: "guest", ID: 8}); response.Error == "" {
		t.Fatal("stale session ID was accepted")
	}
	if response := d.dispatch(request{Action: "start", Side: "guest", Code: "invalid"}); response.Error == "" {
		t.Fatal("non-cloud invite was accepted")
	}
}
