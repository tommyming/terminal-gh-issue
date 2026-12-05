// Package resume holds what gh-triage must do to take part in the Program
// Resume Protocol (OSC 7577) correctly.
//
// See https://www.superlogical.com/rex/docs/build/program-resume
package resume

import (
	"os"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// ChildEnv returns the process environment without the program-resume token.
// A program that reports a resume command must remove the token from every
// child it starts, or the child could register a command that the terminal
// later runs with the user's full rights.
func ChildEnv() []string {
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, ansi.ProgramResumeTokenEnv) {
			continue
		}
		env = append(env, kv)
	}
	return env
}
