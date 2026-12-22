package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/hughobrien/santa-phone/internal/audio"
	"github.com/hughobrien/santa-phone/internal/audiosocket"
	"github.com/hughobrien/santa-phone/internal/gemini"
	"github.com/hughobrien/santa-phone/internal/memory"
)

const (
	// 100 ms of 16 kHz, 16-bit mono PCM (1600 samples * 2 bytes).
	inboundChunkBytes = 3200
	// Pacer tick matching Asterisk AudioSocket 20 ms 8 kHz frames.
	outboundFramePeriod = 20 * time.Millisecond
)

// Config holds runtime parameters for the AudioSocket-to-Gemini bridge.
type Config struct {
	Model           string
	SummaryModel    string
	Voice           string
	Language        string
	ThinkingLevel   string
	PromptFile      string
	Greeting        string
	MaxCallDuration time.Duration
	Now             func() time.Time
}

// Bridge accepts Asterisk AudioSocket TCP connections and bridges each call to Gemini Live.
type Bridge struct {
	cfg       Config
	client    *gemini.Client
	store     *memory.Store
	logger    *slog.Logger
	callWG    sync.WaitGroup
	summaryWG sync.WaitGroup
	summaryMu sync.Mutex
}

// New creates a Bridge.
func New(cfg Config, client *gemini.Client, store *memory.Store, logger *slog.Logger) *Bridge {
	if cfg.Model == "" {
		cfg.Model = gemini.DefaultLiveModel
	}
	if cfg.SummaryModel == "" {
		cfg.SummaryModel = gemini.DefaultSummaryModel
	}
	if cfg.MaxCallDuration <= 0 {
		cfg.MaxCallDuration = 10 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Bridge{
		cfg:    cfg,
		client: client,
		store:  store,
		logger: logger,
	}
}

// Serve accepts AudioSocket connections on ln until ctx is cancelled, then waits
// for active calls and in-flight memory summaries to finish.
func (b *Bridge) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			b.logger.Error("accept failed", "err", err)
			break
		}
		b.callWG.Add(1)
		go func(c net.Conn) {
			defer b.callWG.Done()
			b.handleCall(ctx, c)
		}(conn)
	}

	b.callWG.Wait()
	b.summaryWG.Wait()
	return nil
}

// WaitSummaries waits for any asynchronous post-call memory summarization to finish.
func (b *Bridge) WaitSummaries() {
	b.summaryWG.Wait()
}

type transcriptBuffer struct {
	mu    sync.Mutex
	open  map[string]*openTranscript
	order []string
	turns []memory.Turn
}

type openTranscript struct {
	started time.Time
	source  string
	parts   []string
}

func newTranscriptBuffer() *transcriptBuffer {
	return &transcriptBuffer{
		open: make(map[string]*openTranscript),
	}
}

func (tb *transcriptBuffer) start(id, source string, now time.Time) {
	if source == "" {
		source = "model"
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if _, exists := tb.open[id]; !exists {
		tb.order = append(tb.order, id)
	}
	tb.open[id] = &openTranscript{started: now, source: source}
}

func (tb *transcriptBuffer) delta(id, source, text string, now time.Time) {
	if text == "" {
		return
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	entry, ok := tb.open[id]
	if !ok {
		if source == "" {
			source = "model"
		}
		entry = &openTranscript{started: now, source: source}
		tb.open[id] = entry
		tb.order = append(tb.order, id)
	}
	entry.parts = append(entry.parts, text)
}

func (tb *transcriptBuffer) stop(id string) (memory.Turn, bool) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	entry, ok := tb.open[id]
	if !ok {
		return memory.Turn{}, false
	}
	delete(tb.open, id)
	text := strings.TrimSpace(strings.Join(entry.parts, ""))
	if text == "" {
		return memory.Turn{}, false
	}
	turn := memory.Turn{
		Timestamp: entry.started,
		Source:    entry.source,
		Text:      text,
	}
	tb.turns = append(tb.turns, turn)
	return turn, true
}

func (tb *transcriptBuffer) finalize() []memory.Turn {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	for _, id := range tb.order {
		entry, ok := tb.open[id]
		if !ok {
			continue
		}
		delete(tb.open, id)
		text := strings.TrimSpace(strings.Join(entry.parts, ""))
		if text == "" {
			continue
		}
		tb.turns = append(tb.turns, memory.Turn{
			Timestamp: entry.started,
			Source:    entry.source,
			Text:      text,
		})
	}
	out := make([]memory.Turn, len(tb.turns))
	copy(out, tb.turns)
	return out
}

func (b *Bridge) handleCall(parentCtx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()

	startedAt := b.cfg.Now()

	// Read initial AudioSocket UUID frame with a bounded handshake timeout.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	first, err := audiosocket.ReadPacket(conn)
	if err != nil {
		b.logger.Warn("audiosocket handshake read failed", "remote", conn.RemoteAddr(), "err", err)
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	callID := "unknown"
	var initialAudio *audiosocket.Packet
	if first.Kind == audiosocket.KindUUID {
		if formatted, uerr := audiosocket.FormatUUID(first.Payload); uerr == nil {
			callID = formatted
		}
	} else if first.Kind == audiosocket.KindPCM8k || first.Kind == audiosocket.KindPCM16k {
		initialAudio = &first
	} else if first.Kind == audiosocket.KindHangup {
		return
	}

	log := b.logger.With("call_id", callID)
	log.Info("call started", "remote", conn.RemoteAddr(), "model", b.cfg.Model)

	callCtx, cancelCall := context.WithTimeout(parentCtx, b.cfg.MaxCallDuration)
	defer cancelCall()

	// Ensure blocked conn reads unblock promptly when callCtx ends.
	go func() {
		<-callCtx.Done()
		_ = conn.SetReadDeadline(time.Now())
	}()

	basePrompt, err := memory.LoadPrompt(b.cfg.PromptFile)
	if err != nil {
		log.Error("load prompt failed; falling back to default", "err", err)
		basePrompt = memory.DefaultPrompt
	}
	memText, err := b.store.LoadMemory()
	if err != nil {
		log.Error("load memory failed; continuing without memory", "err", err)
		memText = ""
	}
	duplex := gemini.IsDuplexModel(b.cfg.Model)
	sysInstruction := memory.BuildSystemInstruction(basePrompt, memText, startedAt, duplex)

	interactionID, err := b.client.CreateInteraction(callCtx, gemini.CreateInteractionParams{
		Model:             b.cfg.Model,
		SystemInstruction: sysInstruction,
		Voice:             b.cfg.Voice,
		Language:          b.cfg.Language,
		ThinkingLevel:     b.cfg.ThinkingLevel,
	})
	if err != nil {
		log.Error("create gemini interaction failed", "err", err)
		return
	}
	log = log.With("interaction_id", interactionID)

	sess, err := b.client.ConnectLive(callCtx, interactionID)
	if err != nil {
		log.Error("connect gemini live failed", "err", err)
		return
	}

	var sessMu sync.RWMutex
	getSession := func() *gemini.LiveSession {
		sessMu.RLock()
		defer sessMu.RUnlock()
		return sess
	}
	setSession := func(s *gemini.LiveSession) {
		sessMu.Lock()
		defer sessMu.Unlock()
		sess = s
	}

	// Duplex models omit output.interrupted, so keep outbound queue shallow (~260 ms).
	// Turn-based gemini-live-1 flushes instantly on output.interrupted, so allow a generous burst buffer.
	maxQueueBytes := 1500 * audiosocket.FrameBytes8k // 30 s
	if duplex {
		maxQueueBytes = 13 * audiosocket.FrameBytes8k // 260 ms
	}
	outQueue := audio.NewFrameQueue(maxQueueBytes)
	transcripts := newTranscriptBuffer()

	var wg sync.WaitGroup

	// 1. Outbound AudioSocket pacer (Gemini -> Asterisk at 20 ms cadence).
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(outboundFramePeriod)
		defer ticker.Stop()
		frame := make([]byte, audiosocket.FrameBytes8k)
		for {
			select {
			case <-callCtx.Done():
				return
			case <-ticker.C:
				if !outQueue.PopFrame(frame) {
					continue
				}
				if err := audiosocket.WritePacket(conn, audiosocket.KindPCM8k, frame); err != nil {
					if callCtx.Err() == nil {
						log.Warn("audiosocket write failed", "err", err)
					}
					cancelCall()
					return
				}
			}
		}
	}()

	// 2. Inbound AudioSocket reader (Asterisk -> Gemini 16 kHz PCM in 100 ms chunks).
	wg.Add(1)
	go func() {
		defer wg.Done()
		var upsampler audio.Upsampler8To16
		chunkBuf := make([]byte, 0, inboundChunkBytes*2)

		pushAudio := func(pkt audiosocket.Packet) bool {
			var pcm16k []byte
			switch pkt.Kind {
			case audiosocket.KindPCM8k:
				pcm16k = upsampler.Process(pkt.Payload)
			case audiosocket.KindPCM16k:
				pcm16k = pkt.Payload
			default:
				return true
			}
			chunkBuf = append(chunkBuf, pcm16k...)
			for len(chunkBuf) >= inboundChunkBytes {
				s := getSession()
				if s != nil {
					if err := s.SendAudio(callCtx, chunkBuf[:inboundChunkBytes]); err != nil {
						if callCtx.Err() == nil {
							log.Warn("send audio to gemini failed", "err", err)
						}
						return false
					}
				}
				rem := len(chunkBuf) - inboundChunkBytes
				copy(chunkBuf, chunkBuf[inboundChunkBytes:])
				chunkBuf = chunkBuf[:rem]
			}
			return true
		}

		if initialAudio != nil {
			if !pushAudio(*initialAudio) {
				cancelCall()
				return
			}
		}

		for {
			pkt, err := audiosocket.ReadPacket(conn)
			if err != nil {
				if !errors.Is(err, io.EOF) && callCtx.Err() == nil {
					log.Info("audiosocket closed", "err", err)
				}
				cancelCall()
				return
			}
			switch pkt.Kind {
			case audiosocket.KindHangup:
				log.Info("caller hung up")
				cancelCall()
				return
			case audiosocket.KindDTMF:
				if len(pkt.Payload) > 0 {
					log.Info("caller pressed DTMF", "digit", string(pkt.Payload))
				}
			case audiosocket.KindError:
				log.Warn("audiosocket error frame", "payload", pkt.Payload)
			case audiosocket.KindPCM8k, audiosocket.KindPCM16k:
				if !pushAudio(pkt) {
					cancelCall()
					return
				}
			}
		}
	}()

	// 3. Gemini event receiver (with transparent reconnection on interaction.requires_reconnection).
	wg.Add(1)
	go func() {
		defer wg.Done()
		var downsampler audio.Downsampler24To8
		greeted := false

		for {
			s := getSession()
			evs, err := s.Recv(callCtx)
			if err != nil {
				if callCtx.Err() == nil {
					log.Warn("gemini recv failed", "err", err)
				}
				cancelCall()
				return
			}
			reconnect := false
			for _, ev := range evs {
				switch ev.EventType {
				case "interaction.connected":
					if !greeted && !duplex && b.cfg.Greeting != "" {
						greeted = true
						if err := s.SendText(callCtx, b.cfg.Greeting); err != nil && callCtx.Err() == nil {
							log.Warn("send initial greeting failed", "err", err)
						}
					}
				case "output.audio.append":
					if ev.Data == "" {
						continue
					}
					pcm24k, err := base64.StdEncoding.DecodeString(ev.Data)
					if err != nil {
						log.Warn("decode gemini audio base64 failed", "err", err)
						continue
					}
					pcm8k := downsampler.Process(pcm24k)
					outQueue.Push(pcm8k)
				case "output.interrupted":
					outQueue.Clear()
					downsampler.Reset()
				case "output.transcript.start":
					transcripts.start(ev.TranscriptID, ev.Source, b.cfg.Now())
				case "output.transcript.delta":
					if ev.TranscriptionType != "interim" && ev.Text != "" {
						transcripts.delta(ev.TranscriptID, ev.Source, ev.Text, b.cfg.Now())
					}
				case "output.transcript.stop":
					if turn, ok := transcripts.stop(ev.TranscriptID); ok {
						log.Info("transcript", "source", turn.Source, "text", turn.Text)
					}
				case "interaction.requires_reconnection":
					log.Info("gemini requested reconnection")
					reconnect = true
				case "interaction.completed", "interaction.cancelled":
					log.Info("gemini interaction ended", "event", ev.EventType)
					cancelCall()
					return
				case "error":
					log.Error("gemini server error", "error", ev.Error.String())
					cancelCall()
					return
				}
			}
			if reconnect {
				disCtx, disCancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = s.Disconnect(disCtx)
				disCancel()
				_ = s.Close()

				next, err := b.client.ConnectLive(callCtx, interactionID)
				if err != nil {
					if callCtx.Err() == nil {
						log.Error("gemini reconnect failed", "err", err)
					}
					cancelCall()
					return
				}
				setSession(next)
			}
		}
	}()

	wg.Wait()

	// Complete the Gemini interaction cleanly on a short detached context.
	if s := getSession(); s != nil {
		compCtx, compCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = s.Complete(compCtx)
		compCancel()
		_ = s.Close()
	}

	turns := transcripts.finalize()
	log.Info("call ended", "duration", b.cfg.Now().Sub(startedAt).Round(time.Second), "turns", len(turns))

	if len(turns) == 0 || !b.store.Enabled() {
		return
	}

	path, err := b.store.SaveTranscript(callID, startedAt, turns)
	if err != nil {
		log.Error("save transcript failed", "err", err)
	} else {
		log.Info("saved call transcript", "path", path)
	}

	formatted := memory.FormatTranscript(turns)
	b.summaryWG.Add(1)
	go func() {
		defer b.summaryWG.Done()
		b.summarizeAndSave(log, startedAt, formatted)
	}()
}

func (b *Bridge) summarizeAndSave(log *slog.Logger, callTime time.Time, transcript string) {
	b.summaryMu.Lock()
	defer b.summaryMu.Unlock()

	existing, err := b.store.LoadMemory()
	if err != nil {
		log.Error("load memory for summary failed", "err", err)
		return
	}
	prompt := memory.BuildSummaryPrompt(existing, transcript, callTime)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	updated, err := b.client.GenerateText(ctx, b.cfg.SummaryModel, prompt)
	if err != nil {
		log.Error("summarize call transcript failed", "err", err)
		return
	}
	if strings.TrimSpace(updated) == "" {
		log.Warn("summary model returned empty text; keeping existing memory")
		return
	}
	if err := b.store.SaveMemoryAtomic(updated); err != nil {
		log.Error("save updated memory failed", "err", err)
		return
	}
	log.Info("updated santa memory", "bytes", len(updated))
}
