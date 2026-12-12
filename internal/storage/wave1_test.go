package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestWave1PerJobStaging(t *testing.T) {
	final := filepath.Join(t.TempDir(), "file.zip")
	p1, j1 := StagingPaths(final, "one")
	p2, j2 := StagingPaths(final, "two")
	if p1 == p2 || j1 == j2 {
		t.Fatal("jobs share staging paths")
	}
}

func TestWave1AtomicFinalizeDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	part, dest := filepath.Join(dir, "part"), filepath.Join(dir, "file")
	if err := os.WriteFile(part, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicFinalize(part, dest); err == nil {
		t.Fatal("overwrote existing file")
	}
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "original" {
		t.Fatalf("destination changed: %q, %v", data, err)
	}
}

func TestWave1FilenameUTF16Limit(t *testing.T) {
	name := SanitizeFilename(strings.Repeat("😀", 150) + ".zip")
	if len(utf16.Encode([]rune(name))) > 220 || !strings.HasSuffix(name, ".zip") {
		t.Fatalf("bad truncated filename: %q", name)
	}
}

func TestWave1WriterAcknowledgesAcceptedWriteAfterCancellation(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "part")
	if err != nil {
		t.Fatal(err)
	}
	w := NewCoalescingWriter("id", f, nil, 1)
	entered, proceed := make(chan struct{}), make(chan struct{})
	w.SetWriteHook(func(int64, []byte) error { close(entered); <-proceed; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.WriteBlockAndWait(ctx, BlockWrite{Data: []byte("ok")}) }()
	<-entered
	cancel()
	close(proceed)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if w.FlushedBytes() != 2 {
		t.Fatalf("write not checkpointed")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}
