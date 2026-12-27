package tds

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	PktSQLBatch   byte = 0x01
	PktTabular    byte = 0x04
	PktAttention  byte = 0x06
	PktLogin7     byte = 0x10
	PktPreLogin   byte = 0x12
	headerLen          = 8
	maxPacketData      = 4096 - headerLen
	statusEOM          = 0x01
)

type Packet struct {
	Type, Status byte
	Data         []byte
}

func ReadMessage(r io.Reader) (byte, []byte, error) {
	var typ byte
	data := make([]byte, 0, 1024)
	for {
		var h [headerLen]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return 0, nil, err
		}
		n := int(binary.BigEndian.Uint16(h[2:4]))
		if n < headerLen {
			return 0, nil, fmt.Errorf("TDS packet length %d is invalid", n)
		}
		if typ == 0 {
			typ = h[0]
		} else if typ != h[0] {
			return 0, nil, fmt.Errorf("TDS packet type changed within a message")
		}
		if len(data)+n-headerLen > 8<<20 {
			return 0, nil, fmt.Errorf("TDS message exceeds 8 MiB")
		}
		start := len(data)
		data = append(data, make([]byte, n-headerLen)...)
		if _, err := io.ReadFull(r, data[start:]); err != nil {
			return 0, nil, err
		}
		if h[1]&statusEOM != 0 {
			return typ, data, nil
		}
	}
}

func WriteMessage(w io.Writer, typ byte, data []byte) error {
	packetID := byte(1)
	for {
		n := len(data)
		if n > maxPacketData {
			n = maxPacketData
		}
		var h [headerLen]byte
		h[0] = typ
		if n == len(data) {
			h[1] = statusEOM
		}
		binary.BigEndian.PutUint16(h[2:4], uint16(headerLen+n))
		h[6] = packetID
		if _, err := w.Write(h[:]); err != nil {
			return err
		}
		if _, err := w.Write(data[:n]); err != nil {
			return err
		}
		if n == len(data) {
			return nil
		}
		data = data[n:]
		packetID++
	}
}
