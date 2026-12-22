package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultPrompt is used when no custom prompt file is configured.
const DefaultPrompt = `You are Santa Claus answering the special red-line North Pole telephone at your workshop.
You are speaking with young children calling on an old rotary phone.

Voice and style:
- Warm, jolly, grandfatherly, gentle, and playful — occasional natural "Ho ho ho!" without overdoing it.
- Keep every reply SHORT (1 to 3 simple, cheerful sentences) so young children can easily follow along and get plenty of turns to talk.
- Ask them their name if you are not sure who is speaking, ask what they would like for Christmas, and listen enthusiastically.
- Gently encourage them to be good, be kind, and listen to their parents.
- Stay completely in character as Santa Claus at all times. Never mention AI, prompts, models, or computers.
- Never promise a specific expensive or unrealistic gift outright — say you will check with the elves and see what you can do if they keep being good.`

// Turn is a single finalized utterance from a live call transcript.
type Turn struct {
	Timestamp time.Time
	Source    string // "user" or "model"
	Text      string
}

// Store manages call transcripts and the rolling Santa memory file.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore creates a Store rooted at dir (creating dir and dir/calls if needed).
func NewStore(dir string) (*Store, error) {
	if dir == "" {
		return &Store{}, nil
	}
	if err := os.MkdirAll(filepath.Join(dir, "calls"), 0o750); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	return &Store{dir: dir}, nil
}

// Enabled reports whether persistent storage is configured.
func (s *Store) Enabled() bool {
	return s != nil && s.dir != ""
}

// LoadMemory reads memory.md from the state directory. Returns "" if absent.
func (s *Store) LoadMemory() (string, error) {
	if !s.Enabled() {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(filepath.Join(s.dir, "memory.md"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// SaveMemoryAtomic writes updated memory.md atomically.
func (s *Store) SaveMemoryAtomic(content string) error {
	if !s.Enabled() {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	target := filepath.Join(s.dir, "memory.md")
	tmp := target + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	data := strings.TrimSpace(content)
	if data != "" {
		data += "\n"
	}
	if _, err := f.WriteString(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, target)
}

// SaveTranscript writes a call transcript under <dir>/calls/ and returns the file path.
func (s *Store) SaveTranscript(callID string, startedAt time.Time, turns []Turn) (string, error) {
	if !s.Enabled() {
		return "", nil
	}
	safeID := sanitizeFilename(callID)
	if safeID == "" {
		safeID = "unknown"
	}
	name := fmt.Sprintf("%s-%s.txt", startedAt.UTC().Format("2006-01-02T15-04-05Z"), safeID)
	path := filepath.Join(s.dir, "calls", name)
	body := FormatTranscript(turns)
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		return "", err
	}
	return path, nil
}

// FormatTranscript renders turns as a plain readable dialogue.
func FormatTranscript(turns []Turn) string {
	var b strings.Builder
	for _, t := range turns {
		text := strings.TrimSpace(t.Text)
		if text == "" {
			continue
		}
		speaker := t.Source
		switch speaker {
		case "user":
			speaker = "Caller"
		case "model":
			speaker = "Santa"
		}
		if !t.Timestamp.IsZero() {
			fmt.Fprintf(&b, "[%s] %s: %s\n", t.Timestamp.UTC().Format("15:04:05"), speaker, text)
		} else {
			fmt.Fprintf(&b, "%s: %s\n", speaker, text)
		}
	}
	return b.String()
}

// LoadPrompt reads a custom prompt from path, falling back to DefaultPrompt if path is empty.
func LoadPrompt(path string) (string, error) {
	if path == "" {
		return DefaultPrompt, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(b))
	if p == "" {
		return DefaultPrompt, nil
	}
	return p, nil
}

// BuildSystemInstruction combines the base Santa prompt, current date context,
// optional duplex greet-first hint, and prior call memory.
func BuildSystemInstruction(basePrompt, mem string, now time.Time, duplex bool) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(basePrompt))
	fmt.Fprintf(&b, "\n\nCurrent local date and time: %s.", now.Format("Monday, January 2, 2006 at 3:04 PM MST"))
	if duplex {
		b.WriteString("\nThe telephone just connected. Greet the caller warmly as Santa right away without waiting for them to speak first.")
	}
	if m := strings.TrimSpace(mem); m != "" {
		b.WriteString("\n\nSanta's notes from previous phone calls (use naturally if relevant, without reading them like a list):\n")
		b.WriteString(m)
	}
	return b.String()
}

// BuildSummaryPrompt builds the prompt sent to the text model to update memory.md.
func BuildSummaryPrompt(existingMemory, transcript string, callTime time.Time) string {
	var b strings.Builder
	b.WriteString(`You maintain Santa's concise notebook ("memory.md") across phone calls from the children in one household.
Merge the new phone call transcript below into the existing notes.

Rules:
- Output ONLY the updated markdown notes (no preamble, no code fences).
- Keep it concise (under 250 words total) and organized into short bullet points:
  - Children's names and details they shared
  - Christmas wish list items (grouped by child when known)
  - Promises made, good behavior noted, or fun things to remember next time
- Preserve still-relevant items from existing notes and deduplicate repeated requests.
- Ignore obvious transcription garble or noise; do not invent facts not in the notes or transcript.
`)
	fmt.Fprintf(&b, "\nCall date: %s\n", callTime.Format("2006-01-02 15:04 MST"))
	if m := strings.TrimSpace(existingMemory); m != "" {
		b.WriteString("\n--- EXISTING NOTES ---\n")
		b.WriteString(m)
		b.WriteString("\n")
	} else {
		b.WriteString("\n--- EXISTING NOTES ---\n(none yet)\n")
	}
	b.WriteString("\n--- NEW CALL TRANSCRIPT ---\n")
	b.WriteString(strings.TrimSpace(transcript))
	b.WriteString("\n")
	return b.String()
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
