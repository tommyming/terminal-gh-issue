package resume

import (
	"os"
	"strings"
	"testing"
)

func TestChildEnvDropsResumeToken(t *testing.T) {
	t.Setenv("OSC7577_TOKEN", "secret-token")
	t.Setenv("osc7577_token", "lower-secret")
	t.Setenv("GH_TRIAGE_TEST_KEEP", "yes")
	env := strings.Join(ChildEnv(), "\n")
	if strings.Contains(env, "secret-token") || strings.Contains(env, "lower-secret") ||
		strings.Contains(strings.ToUpper(env), "OSC7577_TOKEN=") {
		t.Fatalf("resume token leaked into child environment:\n%s", env)
	}
	if !strings.Contains(env, "GH_TRIAGE_TEST_KEEP=yes") {
		t.Fatal("other variables were dropped")
	}
	if os.Getenv("OSC7577_TOKEN") != "secret-token" {
		t.Fatal("the app's own environment was modified")
	}
}
