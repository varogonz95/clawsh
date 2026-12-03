package hub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAttachWithoutTerminalIsNotAttached(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "notatty"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = attachExit(context.Background(), nil, "x", f, f)
	if !errors.Is(err, ErrNotAttached) || err.Error() != "attach needs an interactive terminal" {
		t.Fatalf("err = %v, want ErrNotAttached with the original message", err)
	}
}
