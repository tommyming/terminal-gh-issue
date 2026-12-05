// Package config loads gh-triage's settings. The only settings are for AI
// triage; the rest of the app works without a config file, and the app never
// writes one.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// LLM holds the settings of the one provider AI triage talks to.
type LLM struct {
	Provider string `toml:"provider"` // "openai" (any OpenAI-compatible endpoint) or "anthropic"
	BaseURL  string `toml:"base_url"` // OpenAI-compatible provider only
	Model    string `toml:"model"`
	APIKey   string `toml:"api_key"`
}

// Config is the whole config file.
type Config struct {
	LLM LLM `toml:"llm"`
}

// Example is the smallest working configuration, shown when none is set.
// Keep its lines short: it is displayed in an 80-column terminal.
const Example = `[llm]
provider = "openai"                    # or "anthropic"
base_url = "http://localhost:11434/v1" # OpenAI-compatible endpoints
model = "llama3.2"                     # a model your endpoint serves
api_key = "ollama"                     # ignored by localhost endpoints
`

// Dir is the directory config.toml is read from: $XDG_CONFIG_HOME/gh-triage,
// else ~/.config/gh-triage.
func Dir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "gh-triage")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "gh-triage"
	}
	return filepath.Join(home, ".config", "gh-triage")
}

// Load reads config.toml. A missing file is not an error: AI triage is then
// simply unconfigured. Environment variables win over the file.
func Load() (Config, error) {
	var cfg Config
	path := filepath.Join(Dir(), "config.toml")
	data, err := os.ReadFile(path)
	if err == nil {
		err = toml.Unmarshal(data, &cfg)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	cfg.LLM.Provider = strings.TrimSpace(cfg.LLM.Provider)
	cfg.LLM.BaseURL = strings.TrimSpace(cfg.LLM.BaseURL)
	cfg.LLM.Model = strings.TrimSpace(cfg.LLM.Model)
	cfg.LLM.APIKey = strings.TrimSpace(cfg.LLM.APIKey)
	cfg.LLM.applyEnv(os.Getenv)
	return cfg, nil
}

// IsLoopbackURL reports whether rawURL is an http(s) URL pointing at a
// loopback host (localhost, 127.0.0.0/8, ::1).
func IsLoopbackURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// keyEnv names the conventional variable holding each provider's API key.
var keyEnv = map[string]string{"openai": "OPENAI_API_KEY", "anthropic": "ANTHROPIC_API_KEY"}

// KeyEnv returns the conventional environment variable that holds the API key
// of the named provider, or "".
func KeyEnv(provider string) string { return keyEnv[provider] }

func (l *LLM) applyEnv(getenv func(string) string) {
	prevProvider := l.ProviderName()
	if v := strings.TrimSpace(getenv("LLM_PROVIDER")); v != "" {
		l.Provider = v
		if l.ProviderName() != prevProvider {
			// File-scoped endpoint and credential belong to the previous provider.
			l.BaseURL = ""
			l.APIKey = ""
		}
	}
	if v := strings.TrimSpace(getenv("LLM_BASE_URL")); v != "" {
		l.BaseURL = v
	}
	if v := strings.TrimSpace(getenv("LLM_MODEL")); v != "" {
		l.Model = v
	}
	if v := strings.TrimSpace(getenv("LLM_API_KEY")); v != "" {
		l.APIKey = v
	} else if v := strings.TrimSpace(getenv(KeyEnv(l.ProviderName()))); v != "" {
		// Never forward a cloud OPENAI_API_KEY to a configured loopback endpoint.
		if !(l.ProviderName() == "openai" && l.BaseURL != "" && IsLoopbackURL(l.BaseURL)) {
			l.APIKey = v
		}
	}
}

// ProviderName returns the selected provider, with the default applied.
func (l LLM) ProviderName() string {
	if p := strings.TrimSpace(l.Provider); p != "" {
		return strings.ToLower(p)
	}
	return "openai"
}
