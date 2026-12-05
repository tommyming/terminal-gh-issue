package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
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

func TestOpenURLRejectsNonHTTPAndStartDetachedDoesNotHang(t *testing.T) {
	if err := openURL("file:///etc/passwd"); err == nil {
		t.Fatal("openURL accepted file://")
	}
	if runtime.GOOS == "windows" {
		return
	}
	// Immediate failure is returned.
	if err := startDetached(exec.Command("sh", "-c", "exit 7"), 200*time.Millisecond); err == nil {
		t.Fatal("expected immediate non-zero exit error")
	}
	// A long-running opener returns nil once the brief wait elapses instead of blocking.
	start := time.Now()
	cmd := exec.Command("sh", "-c", "sleep 0.5")
	detachCmd(cmd)
	if err := startDetached(cmd, 50*time.Millisecond); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if time.Since(start) >= 400*time.Millisecond {
		t.Fatalf("startDetached blocked for %v", time.Since(start))
	}
}
