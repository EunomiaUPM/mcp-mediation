package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := root()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// TestT_RF_41_CLICommands: version, migrate and config print exist; config print masks secrets.
func TestT_RF_41_CLICommands(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(cfg, []byte("connector:\n  base_url: http://x:1\n  auth:\n    mode: static\n    token: top-secret-token\n"+
		"store:\n  dsn: file:"+filepath.Join(dir, "m.db")+"\n"), 0o600)
	if out, err := run(t, "version"); err != nil || strings.TrimSpace(out) == "" {
		t.Fatalf("version: %v %q", err, out)
	}
	if _, err := run(t, "migrate", "-c", cfg); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	out, err := run(t, "config", "print", "-c", cfg)
	if err != nil || strings.Contains(out, "top-secret-token") || !strings.Contains(out, "http://x:1") {
		t.Fatalf("config print: %v\n%s", err, out)
	}
	for _, sub := range []string{"serve", "eval"} {
		if _, err := run(t, sub, "--help"); err != nil {
			t.Errorf("%s --help: %v", sub, err)
		}
	}
}
