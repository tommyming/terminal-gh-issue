package app

import (
	"fmt"
	"os/exec"
	"runtime"
	"time"

	"github.com/tommyming/terminal-gh-issue/internal/resume"
)

const openerWait = 500 * time.Millisecond

// openURL opens url in the system browser, detached from the terminal session.
// Only http and https URLs are accepted.
func openURL(u string) error {
	if !httpOnly(u) {
		return fmt.Errorf("refusing to open non-http(s) URL")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		// What `start` does for a URL, without going through cmd.exe quoting.
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	cmd.Env = resume.ChildEnv() // the resume token must not reach other programs
	detachCmd(cmd)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return cmd.Run()
	}
	return startDetached(cmd, openerWait)
}

// startDetached starts cmd and waits briefly for immediate launch failures
// (for example, xdg-open exiting non-zero without a display). If the opener
// stays running to host a newly launched browser, it returns nil and reaps the
// child in the background.
func startDetached(cmd *exec.Cmd, wait time.Duration) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(wait):
		return nil
	}
}
