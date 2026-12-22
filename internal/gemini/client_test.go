package gemini

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestCreateConnectAndEvents(t *testing.T) {
	var sawKey string
	var gotConnectID string
	var gotAudioB64 string
	var gotText string

	mux := http.NewServeMux()
	mux.HandleFunc("/v1beta/interactions", func(w http.ResponseWriter, r *http.Request) {
		sawKey = r.Header.Get("x-goog-api-key")
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode create req: %v", err)
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req["store"] != false {
			t.Errorf("store = %v, want false", req["store"])
		}
		if req["model"] != "gemini-live-1" {
			t.Errorf("model = %v, want gemini-live-1", req["model"])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "int-42"})
	})
	mux.HandleFunc("/v1beta/interactions/live", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept ws: %v", err)
			return
		}
		defer func() { _ = conn.CloseNow() }()

		ctx := r.Context()
		// 1. Expect interaction.connect
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		if m["event_type"] == "interaction.connect" {
			gotConnectID, _ = m["id"].(string)
		}
		// Send interaction.connected
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"event_type":"interaction.connected"}`))

		// 2. Expect input text
		_, raw, err = conn.Read(ctx)
		if err != nil {
			return
		}
		var textEv struct {
			EventType string `json:"event_type"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		_ = json.Unmarshal(raw, &textEv)
		if len(textEv.Content) > 0 {
			gotText = textEv.Content[0].Text
		}

		// 3. Expect input.audio.append
		_, raw, err = conn.Read(ctx)
		if err != nil {
			return
		}
		var audioEv map[string]string
		_ = json.Unmarshal(raw, &audioEv)
		gotAudioB64 = audioEv["data"]

		// Reply with a batched envelope containing audio + transcript
		batch := map[string]any{
			"events": []map[string]any{
				{"event_type": "output.audio.append", "data": base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4})},
				{"event_type": "output.transcript.start", "transcript_id": "t1", "source": "model"},
			},
		}
		b, _ := json.Marshal(batch)
		_ = conn.Write(ctx, websocket.MessageText, b)

		// 4. Expect interaction.complete
		_, raw, err = conn.Read(ctx)
		if err != nil {
			return
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"event_type":"interaction.completed"}`))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient("secret-key", srv.URL)
	ctx := context.Background()
	id, err := c.CreateInteraction(ctx, CreateInteractionParams{
		Model:             "gemini-live-1",
		SystemInstruction: "Be Santa",
		Voice:             "Charon",
		Language:          "en-US",
		ThinkingLevel:     "minimal",
	})
	if err != nil {
		t.Fatalf("CreateInteraction: %v", err)
	}
	if id != "int-42" || sawKey != "secret-key" {
		t.Fatalf("id=%q key=%q", id, sawKey)
	}

	sess, err := c.ConnectLive(ctx, id)
	if err != nil {
		t.Fatalf("ConnectLive: %v", err)
	}
	defer func() { _ = sess.Close() }()

	evs, err := sess.Recv(ctx)
	if err != nil || len(evs) != 1 || evs[0].EventType != "interaction.connected" {
		t.Fatalf("connected evs=%+v err=%v", evs, err)
	}
	if err := sess.SendText(ctx, "Greet the caller"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if err := sess.SendAudio(ctx, []byte{9, 8, 7, 6}); err != nil {
		t.Fatalf("SendAudio: %v", err)
	}
	evs, err = sess.Recv(ctx)
	if err != nil || len(evs) != 2 || evs[0].EventType != "output.audio.append" || evs[1].TranscriptID != "t1" {
		t.Fatalf("batched evs=%+v err=%v", evs, err)
	}
	if err := sess.Complete(ctx); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	evs, err = sess.Recv(ctx)
	if err != nil || len(evs) != 1 || evs[0].EventType != "interaction.completed" {
		t.Fatalf("completed evs=%+v err=%v", evs, err)
	}
	if gotConnectID != "int-42" {
		t.Fatalf("connect id = %q", gotConnectID)
	}
	if gotText != "Greet the caller" {
		t.Fatalf("gotText = %q", gotText)
	}
	if gotAudioB64 != base64.StdEncoding.EncodeToString([]byte{9, 8, 7, 6}) {
		t.Fatalf("gotAudioB64 = %q", gotAudioB64)
	}
}

func TestDuplexModelAdjustsThinkingAndVAD(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "dup-1"})
	}))
	defer srv.Close()

	c := NewClient("k", srv.URL)
	if _, err := c.CreateInteraction(context.Background(), CreateInteractionParams{
		Model:         "gemini-live-duplex-1",
		ThinkingLevel: "minimal",
	}); err != nil {
		t.Fatalf("CreateInteraction: %v", err)
	}
	gc := body["generation_config"].(map[string]any)
	if gc["thinking_level"] != "low" {
		t.Fatalf("duplex thinking_level = %v, want low", gc["thinking_level"])
	}
	ac := gc["audio_config"].(map[string]any)
	if _, hasVAD := ac["vad_mode"]; hasVAD {
		t.Fatalf("duplex should omit vad_mode, got %v", ac["vad_mode"])
	}
}

func TestGenerateTextAndListVoices(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1beta/models/gemini-3.5-flash-lite:generateContent", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]string{{"text": "- Wants a red fire truck"}}}},
			},
		})
	})
	mux.HandleFunc("/v1beta/voices", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.RawQuery, "type=prebuilt") {
			t.Errorf("missing type=prebuilt query: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"voices": []map[string]any{
				{"id": "en-us-podcaster-1", "display_name": "Podcaster 1", "language_code": "en-US", "gender": "male", "pitch": "low"},
			},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient("k", srv.URL)
	got, err := c.GenerateText(context.Background(), "gemini-3.5-flash-lite", "summarize")
	if err != nil || got != "- Wants a red fire truck" {
		t.Fatalf("GenerateText = %q, err=%v", got, err)
	}
	voices, err := c.ListVoices(context.Background())
	if err != nil || len(voices) != 1 || voices[0].ID != "en-us-podcaster-1" {
		t.Fatalf("ListVoices = %+v, err=%v", voices, err)
	}
}
