package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	for _, name := range []string{"LLM_PROVIDER", "LLM_BASE_URL", "LLM_MODEL", "LLM_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(name, "")
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(Dir(), "config.toml")

	t.Run("missing file leaves triage unconfigured", func(t *testing.T) {
		cfg, err := Load()
		if err != nil || cfg != (Config{}) {
			t.Fatalf("got %+v, %v", cfg, err)
		}
	})

	t.Run("file values, then environment wins", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "key-from-openai-env")
		if err := os.MkdirAll(Dir(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(Example), 0o644); err != nil {
			t.Fatal(err)
		}
		// OPENAI_API_KEY must not be forwarded to a configured loopback endpoint.
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		want := LLM{Provider: "openai", BaseURL: "http://localhost:11434/v1", Model: "llama3.2", APIKey: "ollama"}
		if cfg.LLM != want {
			t.Fatalf("loopback file: got %+v, want %+v", cfg.LLM, want)
		}

		t.Setenv("LLM_MODEL", " qwen3:4b ")
		t.Setenv("LLM_BASE_URL", "http://elsewhere/v1")
		cfg, err = Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.LLM.Model != "qwen3:4b" || cfg.LLM.BaseURL != "http://elsewhere/v1" || cfg.LLM.APIKey != "key-from-openai-env" {
			t.Errorf("env: got %+v", cfg.LLM)
		}

		// Without an api_key in the file, the provider's conventional variable is used.
		if err := os.WriteFile(path, []byte("[llm]\nprovider = \"openai\"\nmodel = \"m\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err = Load()
		if err != nil || cfg.LLM.APIKey != "key-from-openai-env" {
			t.Errorf("provider key: got %+v, %v", cfg.LLM, err)
		}
		// Switching provider via LLM_PROVIDER drops the file's previous base_url and api_key.
		if err := os.WriteFile(path, []byte(Example), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("LLM_BASE_URL", "")
		t.Setenv("LLM_PROVIDER", "anthropic")
		cfg, err = Load()
		if err != nil || cfg.LLM.Provider != "anthropic" || cfg.LLM.BaseURL != "" || cfg.LLM.APIKey != "" {
			t.Errorf("provider switch leaked old endpoint/key: got %+v, %v", cfg.LLM, err)
		}
		t.Setenv("ANTHROPIC_API_KEY", "key-from-anthropic-env")
		cfg, err = Load()
		if err != nil || cfg.LLM.BaseURL != "" || cfg.LLM.APIKey != "key-from-anthropic-env" {
			t.Errorf("provider key follows provider: got %+v, %v", cfg.LLM, err)
		}
		t.Setenv("LLM_API_KEY", "explicit")
		cfg, err = Load()
		if err != nil || cfg.LLM.APIKey != "explicit" {
			t.Errorf("LLM_API_KEY should win: got %+v, %v", cfg.LLM, err)
		}
	})

	t.Run("OPENAI_API_KEY stays away from a loopback endpoint however it is spelled", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "key-from-openai-env")
		if err := os.MkdirAll(Dir(), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, base := range []string{
			"http://localhost:11434/v1", "http://LOCALHOST:11434/v1", "http://localhost.:11434/v1",
			"http://api.localhost:11434/v1", "http://127.0.0.1:11434/v1", "http://127.5.4.3:11434/v1",
			"http://127.1:11434/v1", "http://0x7f000001:11434/v1", "http://[::1]:11434/v1",
		} {
			if err := os.WriteFile(path, []byte("[llm]\nprovider = \"openai\"\nbase_url = \""+base+"\"\nmodel = \"m\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load()
			if err != nil || cfg.LLM.APIKey != "" {
				t.Errorf("%s: OPENAI_API_KEY was forwarded: got %+v, %v", base, cfg.LLM, err)
			}
		}
		// A remote endpoint still receives it.
		if err := os.WriteFile(path, []byte("[llm]\nprovider = \"openai\"\nbase_url = \"https://api.openai.com/v1\"\nmodel = \"m\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if cfg, err := Load(); err != nil || cfg.LLM.APIKey != "key-from-openai-env" {
			t.Errorf("remote endpoint: got %+v, %v", cfg.LLM, err)
		}
	})

	t.Run("switching from anthropic file to openai drops anthropic key", func(t *testing.T) {
		if err := os.MkdirAll(Dir(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("[llm]\nprovider = \" Anthropic \"\nmodel = \" claude \"\napi_key = \" sk-ant \"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load()
		if err != nil || cfg.LLM.ProviderName() != "anthropic" || cfg.LLM.Model != "claude" || cfg.LLM.APIKey != "sk-ant" {
			t.Fatalf("trimmed file: got %+v, %v", cfg.LLM, err)
		}
		t.Setenv("LLM_PROVIDER", "openai")
		t.Setenv("LLM_BASE_URL", "http://localhost:11434/v1")
		cfg, err = Load()
		if err != nil || cfg.LLM.APIKey != "" {
			t.Fatalf("anthropic key leaked into openai override: got %+v, %v", cfg.LLM, err)
		}
	})

	t.Run("malformed file is an error naming the path", func(t *testing.T) {
		if err := os.WriteFile(path, []byte("[llm\nmodel = "), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestIsLoopbackURL(t *testing.T) {
	cases := map[string]bool{
		"http://localhost:11434/v1":          true,
		"http://LOCALHOST:11434/v1":          true,
		"http://localhost.:11434/v1":         true, // the fully qualified spelling
		"http://api.localhost:11434/v1":      true, // RFC 6761 resolves names under localhost to the loopback address
		"http://API.localhost.:11434/v1":     true,
		"https://localhost/v1":               true,
		"http://127.0.0.1:11434/v1":          true,
		"http://127.5.4.3:11434/v1":          true, // the whole 127.0.0.0/8 range
		"http://127.1:11434/v1":              true, // spellings net.ParseIP rejects and the system resolver accepts
		"http://127.0.1:11434/v1":            true,
		"http://0x7f000001:11434/v1":         true,
		"http://2130706433:11434/v1":         true,
		"http://0177.0.0.1:11434/v1":         true, // octal 127 where the resolver reads it that way
		"http://[::1]:11434/v1":              true,
		"http://[::ffff:127.0.0.1]:11434/v1": true,
		"http://example.com/v1":              false,
		"http://localhost.evil.example/v1":   false,
		"http://localhost@evil.example/v1":   false,
		"http://127:11434/v1":                false, // 0.0.0.127
		"http://2130706432:11434/v1":         true,  // 127.0.0.0
		"http://2147483648:11434/v1":         false, // 128.0.0.0
		"http://1_27.0.0.1:11434/v1":         false,
		"http://0.0.0.0:11434/v1":            false,
		"ftp://localhost/v1":                 false,
		"localhost:11434/v1":                 false, // url.Parse reads localhost as the scheme
		"":                                   false,
	}
	for raw, want := range cases {
		if got := IsLoopbackURL(raw); got != want {
			t.Errorf("IsLoopbackURL(%q) = %v, want %v", raw, got, want)
		}
	}
}
