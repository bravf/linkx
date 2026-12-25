package netipc

import (
	"encoding/binary"
	"io"
	"net"
	"time"
)

const PacketMax = 65507
const PacketIdle = 90 * time.Second

// Carry exactly one datagram, including a zero length one, over local TLS.
type Packets struct{ net.Conn }

func (c Packets) Read(b []byte) (int, error) {
	var h [2]byte
	if _, e := io.ReadFull(c.Conn, h[:]); e != nil {
		return 0, e
	}
	n := int(binary.BigEndian.Uint16(h[:]))
	if n > PacketMax || n > len(b) {
		return 0, io.ErrShortBuffer
	}
	return io.ReadFull(c.Conn, b[:n])
}
func (c Packets) Write(b []byte) (int, error) {
	if len(b) > PacketMax {
		return 0, io.ErrShortBuffer
	}
	frame := make([]byte, len(b)+2)
	binary.BigEndian.PutUint16(frame, uint16(len(b)))
	copy(frame[2:], b)
	n, e := c.Conn.Write(frame)
	if e == nil && n != len(frame) {
		e = io.ErrShortWrite
	}
	return max(n-2, 0), e
}
