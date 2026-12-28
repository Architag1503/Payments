package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/platform/config"
)

func TestEnvReportsEveryProblem(t *testing.T) {
	vars := map[string]string{"PORT": "eighty", "MODE": "fast", "NAME": "  "}
	env := config.New(func(key string) (string, bool) {
		v, ok := vars[key]
		return v, ok
	})

	port := env.Int("PORT", 8080)
	env.OneOf("MODE", "safe", "safe", "strict")
	env.Required("NAME")
	timeout := env.Duration("TIMEOUT", 5*time.Second)

	if port != 8080 || timeout != 5*time.Second {
		t.Errorf("got port %d and timeout %s, want the defaults", port, timeout)
	}
	err := env.Err()
	if err == nil {
		t.Fatal("want an error, got nil")
	}
	for _, key := range []string{"PORT", "MODE", "NAME"} {
		if !strings.Contains(err.Error(), key+":") {
			t.Errorf("error doesn't mention %s:\n%v", key, err)
		}
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist.env")
	if err := config.LoadDotEnv(missing); err != nil {
		t.Fatalf("missing dotenv file should be ignored, got %v", err)
	}

	envLocal := filepath.Join(dir, ".env.local")
	envBase := filepath.Join(dir, ".env")
	if err := os.WriteFile(envLocal, []byte("TEST_CFG_LOCAL=from_local\nTEST_CFG_SHARED=local_wins\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envBase, []byte("TEST_CFG_SHARED=base\nTEST_CFG_BASE=from_base\nTEST_CFG_OS=base\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TEST_CFG_LOCAL", "")
	t.Setenv("TEST_CFG_SHARED", "")
	t.Setenv("TEST_CFG_BASE", "")
	os.Unsetenv("TEST_CFG_LOCAL")
	os.Unsetenv("TEST_CFG_SHARED")
	os.Unsetenv("TEST_CFG_BASE")
	t.Setenv("TEST_CFG_OS", "from_process_env")

	if err := config.LoadDotEnv(envLocal, envBase); err != nil {
		t.Fatalf("LoadDotEnv: %v", err)
	}
	if got := os.Getenv("TEST_CFG_LOCAL"); got != "from_local" {
		t.Errorf("TEST_CFG_LOCAL = %q, want from_local", got)
	}
	if got := os.Getenv("TEST_CFG_SHARED"); got != "local_wins" {
		t.Errorf("TEST_CFG_SHARED = %q, want local_wins", got)
	}
	if got := os.Getenv("TEST_CFG_BASE"); got != "from_base" {
		t.Errorf("TEST_CFG_BASE = %q, want from_base", got)
	}
	if got := os.Getenv("TEST_CFG_OS"); got != "from_process_env" {
		t.Errorf("TEST_CFG_OS = %q, want from_process_env", got)
	}
}
