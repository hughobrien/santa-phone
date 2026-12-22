package audiosocket

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestRoundTripPacket(t *testing.T) {
	var buf bytes.Buffer
	payload := make([]byte, FrameBytes8k)
	for i := range payload {
		payload[i] = byte(i)
	}
	if err := WritePacket(&buf, KindPCM8k, payload); err != nil {
		t.Fatalf("WritePacket: %v", err)
	}
	got, err := ReadPacket(&buf)
	if err != nil {
		t.Fatalf("ReadPacket: %v", err)
	}
	if got.Kind != KindPCM8k {
		t.Fatalf("kind = 0x%02x, want 0x%02x", got.Kind, KindPCM8k)
	}
	if !bytes.Equal(got.Payload, payload) {
		t.Fatalf("payload mismatch")
	}
}

func TestZeroLengthPacket(t *testing.T) {
	var buf bytes.Buffer
	if err := WritePacket(&buf, KindHangup, nil); err != nil {
		t.Fatalf("WritePacket: %v", err)
	}
	got, err := ReadPacket(&buf)
	if err != nil {
		t.Fatalf("ReadPacket: %v", err)
	}
	if got.Kind != KindHangup || len(got.Payload) != 0 {
		t.Fatalf("got kind=0x%02x len=%d, want hangup empty", got.Kind, len(got.Payload))
	}
}

func TestFormatUUID(t *testing.T) {
	raw, err := hex.DecodeString("40325ec25efd4bd3805f53576e581d13")
	if err != nil {
		t.Fatalf("hex decode: %v", err)
	}
	got, err := FormatUUID(raw)
	if err != nil {
		t.Fatalf("FormatUUID: %v", err)
	}
	want := "40325ec2-5efd-4bd3-805f-53576e581d13"
	if got != want {
		t.Fatalf("UUID = %q, want %q", got, want)
	}
	if _, err := FormatUUID(raw[:8]); err == nil {
		t.Fatalf("expected error for short UUID payload")
	}
}
