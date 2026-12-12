package storage

import (
	"context"
	"os"
	"strings"
	"testing"
	"unicode/utf16"
)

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
