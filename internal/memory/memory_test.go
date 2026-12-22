package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreMemoryAndTranscript(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	got, err := s.LoadMemory()
	if err != nil {
		t.Fatalf("LoadMemory missing: %v", err)
	}
	if got != "" {
		t.Fatalf("expected empty memory, got %q", got)
	}

	if err := s.SaveMemoryAtomic("- Alex wants a Lego train"); err != nil {
		t.Fatalf("SaveMemoryAtomic: %v", err)
	}
	got, err = s.LoadMemory()
	if err != nil {
		t.Fatalf("LoadMemory: %v", err)
	}
	if got != "- Alex wants a Lego train" {
		t.Fatalf("memory = %q", got)
	}

	started := time.Date(2026, 12, 22, 18, 30, 0, 0, time.UTC)
	turns := []Turn{
		{Timestamp: started, Source: "model", Text: "Ho ho ho! Merry Christmas!"},
		{Timestamp: started.Add(2 * time.Second), Source: "user", Text: "I want a fire truck!"},
	}
	path, err := s.SaveTranscript("call-123/bad", started, turns)
	if err != nil {
		t.Fatalf("SaveTranscript: %v", err)
	}
	if filepath.Base(path) != "2026-12-22T18-30-00Z-call-123bad.txt" {
		t.Fatalf("unexpected filename: %s", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(raw), "Santa: Ho ho ho!") || !strings.Contains(string(raw), "Caller: I want a fire truck!") {
		t.Fatalf("unexpected transcript body:\n%s", raw)
	}
}

func TestBuildSystemInstruction(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	out := BuildSystemInstruction("Base prompt.", "- Wants a fire truck", now, true)
	if !strings.Contains(out, "Base prompt.") {
		t.Fatalf("missing base prompt in instruction: %s", out)
	}
	if !strings.Contains(out, "Tuesday, December 22, 2026") {
		t.Fatalf("missing date in instruction: %s", out)
	}
	if !strings.Contains(out, "Greet the caller warmly") {
		t.Fatalf("missing duplex greet hint: %s", out)
	}
	if !strings.Contains(out, "- Wants a fire truck") {
		t.Fatalf("missing memory in instruction: %s", out)
	}
}
