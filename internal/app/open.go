package app

import (
	"os/exec"
	"runtime"

	"github.com/tommyming/terminal-gh-issue/internal/resume"
)

// openURL opens url in the system browser. Only http and https URLs get here:
// both link rules in this package reject every other scheme, so an issue
// cannot make the app open anything but a web page.
func openURL(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		// What `start` does for a URL, without going through cmd.exe quoting.
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Env = resume.ChildEnv() // the resume token must not reach other programs
	return cmd.Run()
}
