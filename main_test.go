package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectOverlappingStateBeforeWriting(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), options{codex: root, state: alias, bin: bin, port: 18630})
	if err == nil || !strings.Contains(err.Error(), "inside") {
		t.Fatalf("unexpected error: %v", err)
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
		t.Fatalf("source modified: %v %v", files, err)
	}
}
