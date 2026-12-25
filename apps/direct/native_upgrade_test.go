//go:build linkx_et_test

package main

import (
	"linkx.local/cloud/fabric"
	"linkx.local/direct/internal/easytier"
	"os"

	"testing"
)

func TestDemandDesktop(t *testing.T) {
	core := os.Getenv("LINKX_TEST_CORE")
	factory := fabric.Factory(easytier.FixtureSeed)
	if core != "" {
		factory = fabric.NativeCore(core)
	}
	for _, direct := range []bool{false, true} {
		mode := "relay"
		if direct {
			mode = "direct"
		}
		t.Run(mode, func(t *testing.T) {
			f := easytier.Loopback(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA"))
			if f == nil {
				t.Fatal("native library")
			}
			exerciseTransport(t, !direct, factory, &easytier.RoutedFixture{LoopbackFactory: f, Direct: direct})
		})
	}
}
