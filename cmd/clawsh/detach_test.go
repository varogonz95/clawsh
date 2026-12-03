package main

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDetachArgs(t *testing.T) {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.String("listen", ":7420", "")
	fs.String("claude", "claude", "")
	fs.String("token-file", "", "")
	fs.String("env-file", "", "")
	fs.Bool("detach", false, "")
	if err := fs.Parse([]string{"--detach=1", "--listen", ":9", "--token-file", "tok", "--claude", "bin/claude"}); err != nil {
		t.Fatal(err)
	}
	got, err := detachArgs(fs)
	if err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	want := []string{"--claude=" + filepath.Join(cwd, "bin", "claude"), "--listen=:9", "--token-file=" + filepath.Join(cwd, "tok")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	fs2 := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs2.String("claude", "claude", "")
	_ = fs2.Parse([]string{"--claude", "claude"})
	if got, _ := detachArgs(fs2); !reflect.DeepEqual(got, []string{"--claude=claude"}) {
		t.Fatalf("bare claude name changed: %q", got)
	}
}
