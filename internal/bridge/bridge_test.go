package bridge

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hughobrien/santa-phone/internal/audiosocket"
	"github.com/hughobrien/santa-phone/internal/gemini"
	"github.com/hughobrien/santa-phone/internal/memory"
)

func TestBridgeEndToEndAndMemoryCarryover(t *testing.T) {
	var mu sync.Mutex
	var instructions []string
	var inboundBytes int

	mux := http.NewServeMux()
	mux.HandleFunc("/v1beta/interactions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SystemInstruction string `json:"system_instruction"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		instructions = append(instructions, body.SystemInstruction)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "int-test"})
	})
	mux.HandleFunc("/v1beta/interactions/live", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx := r.Context()

		// Read interaction.connect
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"event_type":"interaction.connected"}`))

		// Send 24 kHz PCM (3 * 320 bytes = 960 bytes -> 320 bytes 8 kHz frame) and transcript events.
		pcm24k := make([]byte, 960*2)
		for i := range pcm24k {
			pcm24k[i] = 0x10
		}
		events := []map[string]any{
			{"event_type": "output.audio.append", "data": base64.StdEncoding.EncodeToString(pcm24k)},
			{"event_type": "output.transcript.start", "transcript_id": "m1", "source": "model"},
			{"event_type": "output.transcript.delta", "transcript_id": "m1", "transcription_type": "final", "text": "Ho ho ho! What do you want for Christmas?"},
			{"event_type": "output.transcript.stop", "transcript_id": "m1"},
			{"event_type": "output.transcript.start", "transcript_id": "u1", "source": "user"},
			{"event_type": "output.transcript.delta", "transcript_id": "u1", "transcription_type": "interim", "text": "fire..."},
			{"event_type": "output.transcript.delta", "transcript_id": "u1", "transcription_type": "final", "text": "A big red fire truck!"},
			{"event_type": "output.transcript.stop", "transcript_id": "u1"},
		}
		b, _ := json.Marshal(map[string]any{"events": events})
		_ = conn.Write(ctx, websocket.MessageText, b)

		// Drain incoming messages until interaction.complete or close.
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ev struct {
				EventType string `json:"event_type"`
				Data      string `json:"data"`
			}
			_ = json.Unmarshal(raw, &ev)
			if ev.EventType == "input.audio.append" {
				if decoded, err := base64.StdEncoding.DecodeString(ev.Data); err == nil {
					mu.Lock()
					inboundBytes += len(decoded)
					mu.Unlock()
				}
			}
			if ev.EventType == "interaction.complete" {
				_ = conn.Write(ctx, websocket.MessageText, []byte(`{"event_type":"interaction.completed"}`))
				return
			}
		}
	})
	mux.HandleFunc("/v1beta/models/gemini-3.8-flash:generateContent", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]string{{"text": "- Child asked for a big red fire truck"}}}},
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	stateDir := t.TempDir()
	store, err := memory.NewStore(stateDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	client := gemini.NewClient("test-key", srv.URL)
	b := New(Config{
		Model:           "gemini-live-1",
		SummaryModel:    "gemini-3.8-flash",
		Greeting:        "Say hello!",
		MaxCallDuration: 15 * time.Second,
		Now:             func() time.Time { return time.Date(2026, 12, 22, 19, 0, 0, 0, time.UTC) },
	}, client, store, nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = b.Serve(serveCtx, ln)
	}()

	runCall := func() bool {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer func() { _ = conn.Close() }()

		uuidBytes, _ := hex.DecodeString("40325ec25efd4bd3805f53576e581d13")
		if err := audiosocket.WritePacket(conn, audiosocket.KindUUID, uuidBytes); err != nil {
			t.Fatalf("write uuid: %v", err)
		}
		// Send 5 frames (100 ms at 8 kHz) -> 3200 bytes at 16 kHz.
		frame := make([]byte, audiosocket.FrameBytes8k)
		for range 5 {
			if err := audiosocket.WritePacket(conn, audiosocket.KindPCM8k, frame); err != nil {
				t.Fatalf("write pcm: %v", err)
			}
		}

		// Wait to receive at least one 8 kHz audio frame back from Santa.
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		pkt, err := audiosocket.ReadPacket(conn)
		gotAudio := err == nil && pkt.Kind == audiosocket.KindPCM8k && len(pkt.Payload) == audiosocket.FrameBytes8k

		_ = audiosocket.WritePacket(conn, audiosocket.KindHangup, nil)
		return gotAudio
	}

	// First call: receive audio, hang up, wait for summary to update memory.md.
	if !runCall() {
		t.Fatalf("first call did not receive outbound 8 kHz audio frame")
	}
	// Allow call teardown to schedule summary goroutine, then wait.
	time.Sleep(150 * time.Millisecond)
	b.WaitSummaries()

	mem, err := store.LoadMemory()
	if err != nil {
		t.Fatalf("LoadMemory: %v", err)
	}
	if !strings.Contains(mem, "big red fire truck") {
		t.Fatalf("memory.md not updated: %q", mem)
	}

	// Second call: verify memory.md was injected into Santa's system instruction.
	if !runCall() {
		t.Fatalf("second call did not receive outbound 8 kHz audio frame")
	}

	cancelServe()
	<-serveDone

	mu.Lock()
	defer mu.Unlock()
	if inboundBytes < 3200 {
		t.Fatalf("inboundBytes = %d, want >= 3200", inboundBytes)
	}
	if len(instructions) < 2 {
		t.Fatalf("expected 2 interactions, got %d", len(instructions))
	}
	if !strings.Contains(instructions[1], "big red fire truck") {
		t.Fatalf("second call system_instruction missing prior memory:\n%s", instructions[1])
	}
}
