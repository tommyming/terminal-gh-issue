package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A fake `open` first on PATH records what the app would have handed the
// system, so the test opens no browser.
func TestOpenURLUsesSystemOpenerWithoutResumeToken(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("exercises the macOS open command")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "opened")
	script := "#!/bin/sh\nprintf '%s|token=%s' \"$1\" \"${OSC7577_TOKEN:-unset}\" > \"" + log + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "open"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OSC7577_TOKEN", "secret-token") // the terminal's resume token

	if err := openURL("https://example.com/x"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(log)
	if err != nil || string(got) != "https://example.com/x|token=unset" {
		t.Fatalf("opener got %q, %v", got, err)
	}
}
