package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hughobrien/santa-phone/internal/bridge"
	"github.com/hughobrien/santa-phone/internal/gemini"
	"github.com/hughobrien/santa-phone/internal/memory"
)

var version = "dev"

func main() {
	var (
		listen          = flag.String("listen", "[::1]:9883", "AudioSocket TCP listen address")
		apiKeyFile      = flag.String("api-key-file", "", "Path to file containing the Gemini API key (fallback: GEMINI_API_KEY env)")
		model           = flag.String("model", gemini.DefaultLiveModel, "Gemini Live model ID (e.g. gemini-live-1 or gemini-live-duplex-1)")
		summaryModel    = flag.String("summary-model", gemini.DefaultSummaryModel, "Gemini text model ID used to summarize calls into memory.md")
		voice           = flag.String("voice", gemini.DefaultVoice, "Prebuilt Gemini voice name")
		language        = flag.String("language", gemini.DefaultLanguage, "BCP-47 language code for speech_config")
		thinkingLevel   = flag.String("thinking-level", "minimal", "Thinking level (minimal, low, medium, high)")
		promptFile      = flag.String("prompt-file", "", "Optional path to a custom Santa system prompt file")
		stateDir        = flag.String("state-dir", "", "Directory for call transcripts and rolling memory.md (empty disables persistence)")
		greeting        = flag.String("greeting", "The phone just rang and you picked it up. Greet the caller warmly as Santa Claus!", "Initial prompt sent on connect for turn-based models (empty to wait for caller)")
		maxCallDuration = flag.Duration("max-call-duration", 10*time.Minute, "Maximum call duration safety guard (protects against an off-hook handset)")
		listVoices      = flag.Bool("list-voices", false, "List available Gemini prebuilt voices and exit")
		voiceFilter     = flag.String("voice-filter", "", "Case-insensitive substring filter for --list-voices")
		showVersion     = flag.Bool("version", false, "Print version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println("santa-phone", version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	apiKey, err := loadAPIKey(*apiKeyFile)
	if err != nil {
		logger.Error("failed to load Gemini API key", "err", err)
		os.Exit(1)
	}

	client := gemini.NewClient(apiKey, gemini.DefaultBaseURL)

	if *listVoices {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		voices, err := client.ListVoices(ctx)
		if err != nil {
			logger.Error("list voices failed", "err", err)
			os.Exit(1)
		}
		needle := strings.ToLower(strings.TrimSpace(*voiceFilter))
		for _, v := range voices {
			line := fmt.Sprintf("%-26s %-6s %-6s %-6s %-20s %s", v.ID, v.LanguageCode, v.Gender, v.Pitch, v.Accent, v.Description)
			if needle != "" && !strings.Contains(strings.ToLower(line), needle) {
				continue
			}
			fmt.Println(strings.TrimSpace(line))
		}
		return
	}

	store, err := memory.NewStore(*stateDir)
	if err != nil {
		logger.Error("failed to initialize state directory", "dir", *stateDir, "err", err)
		os.Exit(1)
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		logger.Error("failed to listen", "addr", *listen, "err", err)
		os.Exit(1)
	}
	logger.Info("santa-phone listening",
		"version", version,
		"addr", ln.Addr().String(),
		"model", *model,
		"summary_model", *summaryModel,
		"voice", *voice,
		"state_dir", *stateDir,
	)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	b := bridge.New(bridge.Config{
		Model:           *model,
		SummaryModel:    *summaryModel,
		Voice:           *voice,
		Language:        *language,
		ThinkingLevel:   *thinkingLevel,
		PromptFile:      *promptFile,
		Greeting:        *greeting,
		MaxCallDuration: *maxCallDuration,
	}, client, store, logger)

	if err := b.Serve(ctx, ln); err != nil {
		logger.Error("bridge exited with error", "err", err)
		os.Exit(1)
	}
	logger.Info("santa-phone stopped cleanly")
}

func loadAPIKey(path string) (string, error) {
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		key := strings.TrimSpace(string(b))
		// Allow KEY=value style credential files as well as a bare key line.
		if after, ok := strings.CutPrefix(key, "GEMINI_API_KEY="); ok {
			key = strings.TrimSpace(after)
		}
		if key == "" {
			return "", errors.New("API key file is empty")
		}
		return key, nil
	}
	if key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); key != "" {
		return key, nil
	}
	return "", errors.New("no API key provided (set --api-key-file or GEMINI_API_KEY)")
}
