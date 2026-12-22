package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	DefaultBaseURL      = "https://generativelanguage.googleapis.com"
	DefaultLiveModel    = "gemini-live-1"
	DefaultSummaryModel = "gemini-3.5-flash-lite"
	DefaultVoice        = "en-us-podcaster-1"
	DefaultLanguage     = "en-US"
)

// IsDuplexModel reports whether model is a full-duplex Live model (e.g. gemini-live-duplex-1).
func IsDuplexModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "duplex")
}

// Client talks to the Gemini Live Interactions API and standard REST endpoints.
type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

// NewClient creates a Gemini API client. If baseURL is empty, DefaultBaseURL is used.
func NewClient(apiKey, baseURL string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	return &Client{
		apiKey:  apiKey,
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// CreateInteractionParams configures a Live Interactions session.
type CreateInteractionParams struct {
	Model             string
	SystemInstruction string
	Voice             string
	Language          string
	ThinkingLevel     string
}

type speechConfigEntry struct {
	Voice    string `json:"voice,omitempty"`
	Language string `json:"language,omitempty"`
}

type audioConfig struct {
	InputStream string `json:"input_stream,omitempty"`
	VADMode     string `json:"vad_mode,omitempty"`
}

type generationConfig struct {
	ThinkingLevel string              `json:"thinking_level,omitempty"`
	SpeechConfig  []speechConfigEntry `json:"speech_config,omitempty"`
	AudioConfig   *audioConfig        `json:"audio_config,omitempty"`
}

type createInteractionRequest struct {
	Model             string           `json:"model"`
	Store             bool             `json:"store"`
	SystemInstruction string           `json:"system_instruction,omitempty"`
	GenerationConfig  generationConfig `json:"generation_config"`
}

type createInteractionResponse struct {
	ID string `json:"id"`
}

// CreateInteraction creates a new Live Interactions session via REST and returns its ID.
func (c *Client) CreateInteraction(ctx context.Context, p CreateInteractionParams) (string, error) {
	if p.Model == "" {
		p.Model = DefaultLiveModel
	}
	duplex := IsDuplexModel(p.Model)

	thinking := p.ThinkingLevel
	if duplex && thinking == "minimal" {
		// gemini-live-duplex-1 rejects "minimal" with INVALID_ARGUMENT.
		thinking = "low"
	}

	ac := &audioConfig{
		InputStream: "audio/pcm;rate=16000",
	}
	if !duplex {
		ac.VADMode = "auto"
	}

	gc := generationConfig{
		ThinkingLevel: thinking,
		AudioConfig:   ac,
	}
	if p.Voice != "" || p.Language != "" {
		gc.SpeechConfig = []speechConfigEntry{{
			Voice:    p.Voice,
			Language: p.Language,
		}}
	}

	reqBody := createInteractionRequest{
		Model:             p.Model,
		Store:             false,
		SystemInstruction: p.SystemInstruction,
		GenerationConfig:  gc,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal create interaction: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1beta/interactions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("create interaction request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read create interaction response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("create interaction failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var out createInteractionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode create interaction response: %w", err)
	}
	if out.ID == "" {
		return "", errors.New("create interaction returned empty id")
	}
	return out.ID, nil
}

// APIError is the error payload embedded in a server error event.
type APIError struct {
	Code    any    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func (e *APIError) String() string {
	if e == nil {
		return ""
	}
	if e.Code != nil {
		return fmt.Sprintf("%v: %s", e.Code, e.Message)
	}
	return e.Message
}

// ServerEvent represents a single event received over the Live Interactions WebSocket.
type ServerEvent struct {
	EventType         string    `json:"event_type"`
	InteractionID     string    `json:"interaction_id,omitempty"`
	Status            string    `json:"status,omitempty"`
	Data              string    `json:"data,omitempty"`
	MimeType          string    `json:"mime_type,omitempty"`
	StreamID          string    `json:"stream_id,omitempty"`
	TranscriptID      string    `json:"transcript_id,omitempty"`
	Source            string    `json:"source,omitempty"`
	TranscriptionType string    `json:"transcription_type,omitempty"`
	Text              string    `json:"text,omitempty"`
	Error             *APIError `json:"error,omitempty"`
}

// LiveSession wraps an attached Live Interactions WebSocket connection.
type LiveSession struct {
	id   string
	conn *websocket.Conn
	wmu  sync.Mutex
}

// ConnectLive attaches to a pre-created interaction over WSS /v1beta/interactions/live.
func (c *Client) ConnectLive(ctx context.Context, interactionID string) (*LiveSession, error) {
	wsURL, err := c.websocketURL("/v1beta/interactions/live")
	if err != nil {
		return nil, err
	}
	headers := http.Header{}
	headers.Set("x-goog-api-key", c.apiKey)

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: headers,
	})
	if err != nil {
		if resp != nil {
			defer func() { _ = resp.Body.Close() }()
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return nil, fmt.Errorf("websocket dial (%d): %w (%s)", resp.StatusCode, err, strings.TrimSpace(string(b)))
		}
		return nil, fmt.Errorf("websocket dial: %w", err)
	}
	// Audio bursts in base64 can exceed the default 32 KiB limit.
	conn.SetReadLimit(4 << 20)

	s := &LiveSession{id: interactionID, conn: conn}
	if err := s.sendJSON(ctx, map[string]any{
		"event_type": "interaction.connect",
		"id":         interactionID,
	}); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "connect frame failed")
		return nil, fmt.Errorf("send interaction.connect: %w", err)
	}
	return s, nil
}

// ID returns the interaction ID this session is attached to.
func (s *LiveSession) ID() string {
	return s.id
}

// SendAudio sends one 16 kHz 16-bit LE mono PCM audio chunk via input.audio.append.
func (s *LiveSession) SendAudio(ctx context.Context, pcm16k []byte) error {
	return s.sendJSON(ctx, map[string]any{
		"event_type": "input.audio.append",
		"data":       base64.StdEncoding.EncodeToString(pcm16k),
	})
}

// SendText sends a discrete text turn (supported on gemini-live-1, not gemini-live-duplex-1).
func (s *LiveSession) SendText(ctx context.Context, text string) error {
	return s.sendJSON(ctx, map[string]any{
		"event_type": "input",
		"content": []map[string]string{
			{"type": "text", "text": text},
		},
	})
}

// Complete requests clean server-side completion of the interaction.
func (s *LiveSession) Complete(ctx context.Context) error {
	return s.sendJSON(ctx, map[string]any{
		"event_type": "interaction.complete",
	})
}

// Disconnect detaches without completing the server-side interaction (used before reconnect).
func (s *LiveSession) Disconnect(ctx context.Context) error {
	return s.sendJSON(ctx, map[string]any{
		"event_type": "interaction.disconnect",
	})
}

// Close closes the underlying WebSocket connection.
func (s *LiveSession) Close() error {
	return s.conn.Close(websocket.StatusNormalClosure, "bye")
}

// Recv reads the next WebSocket frame and returns one or more decoded ServerEvents.
// Handles both single event objects and {"events": [...]} batch envelopes.
func (s *LiveSession) Recv(ctx context.Context) ([]ServerEvent, error) {
	_, data, err := s.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Events []ServerEvent `json:"events"`
	}
	if err := json.Unmarshal(data, &envelope); err == nil && len(envelope.Events) > 0 {
		return envelope.Events, nil
	}
	var single ServerEvent
	if err := json.Unmarshal(data, &single); err != nil {
		return nil, fmt.Errorf("decode server event: %w", err)
	}
	if single.EventType == "" {
		return nil, fmt.Errorf("server frame missing event_type: %s", string(data))
	}
	return []ServerEvent{single}, nil
}

func (s *LiveSession) sendJSON(ctx context.Context, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.conn.Write(ctx, websocket.MessageText, payload)
}

func (c *Client) websocketURL(path string) (string, error) {
	u, err := url.Parse(c.baseURL)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	return u.String(), nil
}

// GenerateText calls the standard Gemini generateContent endpoint and returns the text response.
func (c *Client) GenerateText(ctx context.Context, model, prompt string) (string, error) {
	if model == "" {
		model = DefaultSummaryModel
	}
	reqBody := map[string]any{
		"contents": []map[string]any{
			{
				"parts": []map[string]string{
					{"text": prompt},
				},
			},
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", c.baseURL, url.PathEscape(model))
	var body []byte
	var lastErr error
	for attempt := range 3 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(attempt) * 2 * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", c.apiKey)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("generateContent request: %w", err)
			continue
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("read generateContent response: %w", readErr)
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			lastErr = fmt.Errorf("generateContent failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("generateContent failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		body = b
		lastErr = nil
		break
	}
	if lastErr != nil {
		return "", lastErr
	}

	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode generateContent response: %w", err)
	}
	if len(out.Candidates) == 0 {
		return "", errors.New("generateContent returned no candidates")
	}
	var b strings.Builder
	for _, p := range out.Candidates[0].Content.Parts {
		b.WriteString(p.Text)
	}
	return strings.TrimSpace(b.String()), nil
}

// Voice represents an entry returned by GET /v1beta/voices?type=prebuilt.
type Voice struct {
	ID           string `json:"id"`
	DisplayName  string `json:"display_name,omitempty"`
	LanguageCode string `json:"language_code,omitempty"`
	Accent       string `json:"accent,omitempty"`
	Gender       string `json:"gender,omitempty"`
	Pitch        string `json:"pitch,omitempty"`
	Description  string `json:"description,omitempty"`
}

// ListVoices queries GET /v1beta/voices?type=prebuilt across all pages.
func (c *Client) ListVoices(ctx context.Context) ([]Voice, error) {
	var all []Voice
	pageToken := ""
	for range 50 {
		u := c.baseURL + "/v1beta/voices?type=prebuilt&pageSize=200"
		if pageToken != "" {
			u += "&pageToken=" + url.QueryEscape(pageToken)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-goog-api-key", c.apiKey)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("list voices: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read list voices: %w", readErr)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("list voices failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var page struct {
			Voices             []Voice `json:"voices"`
			NextPageToken      string  `json:"nextPageToken"`
			NextPageTokenSnake string  `json:"next_page_token"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("decode list voices: %w", err)
		}
		all = append(all, page.Voices...)
		pageToken = page.NextPageTokenSnake
		if pageToken == "" {
			pageToken = page.NextPageToken
		}
		if pageToken == "" {
			break
		}
	}
	return all, nil
}
