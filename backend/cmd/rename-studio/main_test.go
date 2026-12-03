package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestWithStdinEOFCancelsOnPipeClose(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = r.Close()
		_ = w.Close()
	}()

	ctx, cancel := withStdinEOF(context.Background(), r)
	defer cancel()

	select {
	case <-ctx.Done():
		t.Fatal("context cancelled while stdin pipe write end was still open")
	case <-time.After(50 * time.Millisecond):
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("expected context to cancel after stdin pipe EOF")
	}
}
