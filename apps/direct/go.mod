module linkx.local/direct

go 1.27.4

require (
	github.com/Microsoft/go-winio v0.6.2
	github.com/coder/websocket v1.8.17
	github.com/hashicorp/yamux v0.1.2
	github.com/quic-go/quic-go v0.67.0
	golang.org/x/crypto v0.60.0
	golang.org/x/net v0.64.0
	golang.org/x/sys v0.50.0
	golang.org/x/time v0.15.0
	golang.zx2c4.com/wireguard v0.0.0-20261024220952-b3bc704ef0ee
	golang.zx2c4.com/wireguard/windows v1.1.1
	gvisor.dev/gvisor v0.0.0-20261223085616-0cccdb92ec0c
	linkx.local/cloud v0.0.0
)

require (
	github.com/google/btree v1.1.2 // indirect
	golang.org/x/exp v0.0.0-20250711185948-6ae5c78190dc // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
)

replace linkx.local/cloud => ../../cloud
