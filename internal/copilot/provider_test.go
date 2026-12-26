package copilot

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFakeGH(t *testing.T, script string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), mode); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}
	return path
}

func TestGHCLIProviderTimesOut(t *testing.T) {
	p := NewGHCLIProvider(writeFakeGH(t, "sleep 30", 0o755))
	p.timeout = 50 * time.Millisecond

	started := time.Now()
	_, err := p.Fetch(context.Background())
	if kind := KindOf(err); kind != ErrorKindNetwork {
		t.Errorf("kind = %q (%v), want %q", kind, err, ErrorKindNetwork)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("fetch returned after %v", elapsed)
	}
}

func TestGHCLIProviderNotExecutable(t *testing.T) {
	_, err := NewGHCLIProvider(writeFakeGH(t, "exit 0", 0o644)).Fetch(context.Background())
	if kind := KindOf(err); kind != ErrorKindGHMissing {
		t.Errorf("kind = %q (%v), want %q", kind, err, ErrorKindGHMissing)
	}
}
