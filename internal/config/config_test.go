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
