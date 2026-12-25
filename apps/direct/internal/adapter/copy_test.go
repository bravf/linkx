package adapter

import (
	"gvisor.dev/gvisor/pkg/buffer"
	"testing"
)

func BenchmarkInboundCopy(b *testing.B) {
	for _, mode := range []string{"previous", "current"} {
		b.Run(mode, func(b *testing.B) {
			raw := make([]byte, 1400)
			b.ReportAllocs()
			for b.Loop() {
				src := raw
				if mode == "previous" {
					src = append([]byte(nil), raw...)
				}
				pkt := buffer.MakeWithData(src)
				pkt.Release()
			}
		})
	}
}
