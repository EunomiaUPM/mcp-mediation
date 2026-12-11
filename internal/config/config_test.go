package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func write(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestT_RF_20_DefaultsFileAndEnvPrecedence(t *testing.T) {
	p := write(t, "connector:\n  base_url: http://file:1100\n  probe:\n    interval: 7s\n")
	t.Setenv("MCPDS_CONNECTOR_BASE_URL", "http://env:1100")
	t.Setenv("MCPDS_CONNECTOR_PEERS", `[{"alias":"p","url":"http://p:1200"}]`)
	t.Setenv("MCPDS_SERVER_HTTP_AUTH_TOKENS", "a, b")
	t.Setenv("MCPDS_TOOLS_ENABLED_STOP_TRANSFER", "false")
	cfg, err := Load(viper.New(), p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Connector.BaseURL != "http://env:1100" || cfg.Connector.Probe.Interval != 7*time.Second {
		t.Fatalf("precedence: %s %s", cfg.Connector.BaseURL, cfg.Connector.Probe.Interval)
	}
	if len(cfg.Connector.Peers) != 1 || cfg.Connector.Peers[0].URL != "http://p:1200" {
		t.Fatalf("peers from env: %+v", cfg.Connector.Peers)
	}
	if strings.Join(cfg.Server.HTTP.Auth.Tokens, "|") != "a|b" {
		t.Fatalf("tokens: %v", cfg.Server.HTTP.Auth.Tokens)
	}
	if cfg.ToolEnabled("stop_transfer") || !cfg.ToolEnabled("list_datasets") {
		t.Fatal("allowlist from env")
	}
	if !cfg.Orchestration.AutoContract || cfg.Negotiation.Initiator != "mcp" {
		t.Fatal("decided defaults: auto_contract on, initiator mcp")
	}
}

func TestT_RF_20_SecretFilesAndMasking(t *testing.T) {
	sec := filepath.Join(t.TempDir(), "tok")
	_ = os.WriteFile(sec, []byte("super-secret\n"), 0o600)
	t.Setenv("MCPDS_CONNECTOR_AUTH_MODE", "static")
	t.Setenv("MCPDS_CONNECTOR_AUTH_TOKEN_FILE", sec)
	t.Setenv("MCPDS_STORE_DRIVER", "postgres")
	t.Setenv("MCPDS_STORE_DSN", "postgres://u:pw@db:5432/x")
	cfg, err := Load(viper.New(), write(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Connector.Auth.Token != "super-secret" {
		t.Fatal("token_file not resolved")
	}
	m := cfg.Masked()
	s := strings.ToLower(strings.Join([]string{toString(m)}, ""))
	if strings.Contains(s, "super-secret") || strings.Contains(s, ":pw@") {
		t.Fatalf("secret visible in masked config: %s", s)
	}
}

func toString(v any) string {
	var b strings.Builder
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, v := range t {
				b.WriteString(k + "=")
				walk(v)
			}
		case []any:
			for _, v := range t {
				walk(v)
			}
		case string:
			b.WriteString(t + ";")
		}
	}
	walk(v)
	return b.String()
}

func TestValidation(t *testing.T) {
	bad := map[string]string{
		"MCPDS_SERVER_TRANSPORT":    "http", // http without tokens nor insecure
		"MCPDS_CONNECTOR_AUTH_MODE": "static",
		"MCPDS_STORE_RECORD_ARGS":   "everything",
		"MCPDS_TRANSFER_FORMAT":     "http+push",
	}
	for k, v := range bad {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := Load(viper.New(), write(t, "")); err == nil {
				t.Fatalf("%s=%s accepted", k, v)
			}
		})
	}
	if _, err := Load(viper.New(), write(t, "")); err != nil {
		t.Fatalf("baseline must be valid: %v", err)
	}
	if _, err := Load(viper.New(), write(t, "tools:\n  enabled:\n    rm_rf: true\n")); err == nil {
		t.Fatal("unknown tool accepted")
	}
}

// TestT_RF_20_RelativePathsFollowTheConfigFile: relative DSN and secret files resolve against the config's folder.
func TestT_RF_20_RelativePathsFollowTheConfigFile(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "token"), []byte("s3cret\n"), 0o600)
	file := filepath.Join(dir, "config.yaml")
	os.WriteFile(file, []byte("store:\n  dsn: file:var/x.db?_pragma=busy_timeout(5000)\nconnector:\n  auth:\n    mode: static\n    token_file: token\n"), 0o600)
	t.Chdir(t.TempDir())
	cfg, err := Load(viper.New(), file)
	if err != nil {
		t.Fatal(err)
	}
	if want := "file:" + filepath.Join(dir, "var/x.db") + "?_pragma=busy_timeout(5000)"; cfg.Store.DSN != want {
		t.Fatalf("dsn %q, want %q", cfg.Store.DSN, want)
	}
	if cfg.Connector.Auth.Token != "s3cret" {
		t.Fatalf("token file not resolved: %q", cfg.Connector.Auth.Token)
	}
}

// TestT_RF_20_PeersShortForm: connector.peers accepts "alias=url" lists from env as well as JSON.
func TestT_RF_20_PeersShortForm(t *testing.T) {
	t.Setenv("MCPDS_CONNECTOR_PEERS", "provider-a=http://127.0.0.1:1200, provider-b=https://b.example/agent")
	file := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(file, []byte("{}\n"), 0o600)
	cfg, err := Load(viper.New(), file)
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Connector.Peers; len(p) != 2 || p[1].Alias != "provider-b" || p[1].URL != "https://b.example/agent" {
		t.Fatalf("peers %+v", p)
	}
	if _, err := parsePeers("provider-a"); err == nil {
		t.Fatal("an entry without url must fail")
	}
}

// TestT_RF_50_VisualizationRules: local hints load from YAML or env JSON and are validated.
func TestT_RF_50_VisualizationRules(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(file, []byte(`tools:
  visualizations:
    - dataset_id: urn:dataset:1
      chart: line
      x: date
      y: [temp]
      labels: {temp: Temperature}
`), 0o600)
	cfg, err := Load(viper.New(), file)
	if err != nil {
		t.Fatal(err)
	}
	if r := cfg.Tools.Visualizations; len(r) != 1 || r[0].DatasetID != "urn:dataset:1" || r[0].Chart != "line" ||
		len(r[0].Y) != 1 || r[0].Labels["temp"] != "Temperature" || !cfg.Tools.Apps {
		t.Fatalf("yaml: %+v apps=%v", r, cfg.Tools.Apps)
	}
	t.Setenv("MCPDS_TOOLS_VISUALIZATIONS", `[{"dataset_id":"urn:dataset:2","chart":"bar","x":"k","y":["v"]}]`)
	t.Setenv("MCPDS_TOOLS_APPS", "false")
	if cfg, err = Load(viper.New(), file); err != nil {
		t.Fatal(err)
	}
	if r := cfg.Tools.Visualizations; len(r) != 1 || r[0].Chart != "bar" || cfg.Tools.Apps {
		t.Fatalf("env: %+v apps=%v", r, cfg.Tools.Apps)
	}
	t.Setenv("MCPDS_TOOLS_VISUALIZATIONS", `[{"chart":"pie"}]`)
	if _, err = Load(viper.New(), file); err == nil || !strings.Contains(err.Error(), "dataset_id") || !strings.Contains(err.Error(), "chart must be") {
		t.Fatalf("want validation errors, got %v", err)
	}
}

// TestT_RF_40_AdminListener: the console shares the MCP port under http, keeps 127.0.0.1:9464 under stdio, and a
// shared console needs its own token.
func TestT_RF_40_AdminListener(t *testing.T) {
	load := func(yaml string) (*Config, error) {
		file := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(file, []byte(yaml), 0o600)
		return Load(viper.New(), file)
	}
	cfg, err := load("{}\n")
	if err != nil || cfg.AdminShared() || cfg.AdminAddr() != DefaultAdminAddr {
		t.Fatalf("stdio: shared=%v addr=%q err=%v", cfg.AdminShared(), cfg.AdminAddr(), err)
	}
	httpCfg := "server: {transport: http, http: {auth: {tokens: [t]}}}\n"
	if _, err := load(httpCfg); err == nil || !strings.Contains(err.Error(), "admin.token") {
		t.Fatalf("shared console without admin token must fail, got %v", err)
	}
	cfg, err = load(httpCfg + "admin: {token: adm}\n")
	if err != nil || !cfg.AdminShared() || cfg.AdminAddr() != "" {
		t.Fatalf("http shared: shared=%v addr=%q err=%v", cfg.AdminShared(), cfg.AdminAddr(), err)
	}
	cfg, err = load(httpCfg + "admin: {addr: '127.0.0.1:9500'}\n")
	if err != nil || cfg.AdminShared() || cfg.AdminAddr() != "127.0.0.1:9500" {
		t.Fatalf("http separate: shared=%v addr=%q err=%v", cfg.AdminShared(), cfg.AdminAddr(), err)
	}
}
