package audiosocket

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Packet kinds defined by Asterisk's AudioSocket protocol.
// See https://docs.asterisk.org/Configuration/Channel-Driver/AudioSocket/
const (
	KindHangup byte = 0x00
	KindUUID   byte = 0x01
	KindDTMF   byte = 0x03
	KindPCM8k  byte = 0x10 // 8 kHz, 16-bit signed linear mono PCM (little-endian)
	KindPCM16k byte = 0x12 // 16 kHz, 16-bit signed linear mono PCM (little-endian)
	KindError  byte = 0xff
)

// FrameBytes8k is one 20 ms frame of 8 kHz 16-bit mono PCM (160 samples * 2 bytes).
const FrameBytes8k = 320

// Packet is a single AudioSocket protocol frame.
type Packet struct {
	Kind    byte
	Payload []byte
}

// ReadPacket reads one framed AudioSocket message from r.
func ReadPacket(r io.Reader) (Packet, error) {
	var hdr [3]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Packet{}, err
	}
	kind := hdr[0]
	n := int(binary.BigEndian.Uint16(hdr[1:3]))
	var payload []byte
	if n > 0 {
		payload = make([]byte, n)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Packet{}, err
		}
	}
	return Packet{Kind: kind, Payload: payload}, nil
}

// WritePacket writes one framed AudioSocket message to w.
func WritePacket(w io.Writer, kind byte, payload []byte) error {
	if len(payload) > 0xffff {
		return fmt.Errorf("audiosocket payload too large: %d bytes", len(payload))
	}
	buf := make([]byte, 3+len(payload))
	buf[0] = kind
	binary.BigEndian.PutUint16(buf[1:3], uint16(len(payload)))
	copy(buf[3:], payload)
	_, err := w.Write(buf)
	return err
}

// FormatUUID formats a 16-byte binary AudioSocket UUID payload as a canonical UUID string.
func FormatUUID(b []byte) (string, error) {
	if len(b) != 16 {
		return "", errors.New("audiosocket UUID payload must be 16 bytes")
	}
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
