// Package config loads the service configuration from defaults, config.yaml, env (MCPDS_*) and flags.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

type Config struct {
	Server        Server        `mapstructure:"server" json:"server"`
	Connector     Connector     `mapstructure:"connector" json:"connector"`
	Catalog       Catalog       `mapstructure:"catalog" json:"catalog"`
	Negotiation   Negotiation   `mapstructure:"negotiation" json:"negotiation"`
	Transfer      Transfer      `mapstructure:"transfer" json:"transfer"`
	Orchestration Orchestration `mapstructure:"orchestration" json:"orchestration"`
	Tools         Tools         `mapstructure:"tools" json:"tools"`
	Store         Store         `mapstructure:"store" json:"store"`
	Admin         Admin         `mapstructure:"admin" json:"admin"`
	Telemetry     Telemetry     `mapstructure:"telemetry" json:"telemetry"`
	Startup       Startup       `mapstructure:"startup" json:"startup"`
}

type Server struct {
	Name            string        `mapstructure:"name" json:"name"`
	Transport       string        `mapstructure:"transport" json:"transport"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout" json:"shutdown_timeout"`
	HTTP            ServerHTTP    `mapstructure:"http" json:"http"`
}

type ServerHTTP struct {
	Addr           string     `mapstructure:"addr" json:"addr"`
	Path           string     `mapstructure:"path" json:"path"`
	AllowedOrigins []string   `mapstructure:"allowed_origins" json:"allowed_origins"`
	MaxBodyBytes   int64      `mapstructure:"max_body_bytes" json:"max_body_bytes"`
	Auth           ServerAuth `mapstructure:"auth" json:"auth"`
	Insecure       bool       `mapstructure:"insecure" json:"insecure"`
}

type ServerAuth struct {
	Mode     string   `mapstructure:"mode" json:"mode"`
	Tokens   []string `mapstructure:"tokens" json:"tokens" secret:"true"`
	JWKSURL  string   `mapstructure:"jwks_url" json:"jwks_url"`
	Issuer   string   `mapstructure:"issuer" json:"issuer"`
	Audience string   `mapstructure:"audience" json:"audience"`
}

type Connector struct {
	BaseURL               string   `mapstructure:"base_url" json:"base_url"`
	APIVersion            string   `mapstructure:"api_version" json:"api_version"`
	Auth                  Auth     `mapstructure:"auth" json:"auth"`
	TLS                   TLS      `mapstructure:"tls" json:"tls"`
	Timeouts              Timeouts `mapstructure:"timeouts" json:"timeouts"`
	Retries               Retries  `mapstructure:"retries" json:"retries"`
	Breaker               Breaker  `mapstructure:"breaker" json:"breaker"`
	DataplaneAllowedHosts []string `mapstructure:"dataplane_allowed_hosts" json:"dataplane_allowed_hosts"`
	Peers                 []Peer   `mapstructure:"peers" json:"peers"`
	Probe                 Probe    `mapstructure:"probe" json:"probe"`
}

type Auth struct {
	Mode      string `mapstructure:"mode" json:"mode"`
	Header    string `mapstructure:"header" json:"header"`
	Scheme    string `mapstructure:"scheme" json:"scheme"`
	Token     string `mapstructure:"token" json:"token" secret:"true"`
	TokenFile string `mapstructure:"token_file" json:"token_file"`
	OIDC      OIDC   `mapstructure:"oidc" json:"oidc"`
}

type OIDC struct {
	TokenURL         string        `mapstructure:"token_url" json:"token_url"`
	Grant            string        `mapstructure:"grant" json:"grant"`
	ClientID         string        `mapstructure:"client_id" json:"client_id"`
	ClientSecret     string        `mapstructure:"client_secret" json:"client_secret" secret:"true"`
	ClientSecretFile string        `mapstructure:"client_secret_file" json:"client_secret_file"`
	Username         string        `mapstructure:"username" json:"username"`
	Password         string        `mapstructure:"password" json:"password" secret:"true"`
	PasswordFile     string        `mapstructure:"password_file" json:"password_file"`
	Scopes           []string      `mapstructure:"scopes" json:"scopes"`
	RefreshSkew      time.Duration `mapstructure:"refresh_skew" json:"refresh_skew"`
}

type TLS struct {
	CAFile             string `mapstructure:"ca_file" json:"ca_file"`
	InsecureSkipVerify bool   `mapstructure:"insecure_skip_verify" json:"insecure_skip_verify"`
}

type Timeouts struct {
	Connect   time.Duration `mapstructure:"connect" json:"connect"`
	Request   time.Duration `mapstructure:"request" json:"request"`
	Dataplane time.Duration `mapstructure:"dataplane" json:"dataplane"`
}

type Retries struct {
	MaxAttempts    int           `mapstructure:"max_attempts" json:"max_attempts"`
	InitialBackoff time.Duration `mapstructure:"initial_backoff" json:"initial_backoff"`
}

type Breaker struct {
	Failures uint32        `mapstructure:"failures" json:"failures"`
	Window   time.Duration `mapstructure:"window" json:"window"`
	OpenFor  time.Duration `mapstructure:"open_for" json:"open_for"`
}

type Peer struct {
	Alias       string `mapstructure:"alias" json:"alias"`
	DID         string `mapstructure:"did" json:"did"`
	URL         string `mapstructure:"url" json:"url"`
	DSPAddress  string `mapstructure:"dsp_address" json:"dsp_address"`
	Description string `mapstructure:"description" json:"description"`
}

type Probe struct {
	Interval         time.Duration `mapstructure:"interval" json:"interval"`
	IntervalWhenDown time.Duration `mapstructure:"interval_when_down" json:"interval_when_down"`
	FailuresToDown   int           `mapstructure:"failures_to_down" json:"failures_to_down"`
	DegradedLatency  time.Duration `mapstructure:"degraded_latency" json:"degraded_latency"`
}

type Catalog struct {
	CacheTTL         time.Duration `mapstructure:"cache_ttl" json:"cache_ttl"`
	MaxLimit         int           `mapstructure:"max_limit" json:"max_limit"`
	IncludeRawOffers bool          `mapstructure:"include_raw_offers" json:"include_raw_offers"`
}

type Negotiation struct {
	AutoVerify  bool          `mapstructure:"auto_verify" json:"auto_verify"`
	MaxWait     time.Duration `mapstructure:"max_wait" json:"max_wait"`
	PollInitial time.Duration `mapstructure:"poll_initial" json:"poll_initial"`
	PollMax     time.Duration `mapstructure:"poll_max" json:"poll_max"`
	Initiator   string        `mapstructure:"initiator" json:"initiator"`
}

type Transfer struct {
	Format    string        `mapstructure:"format" json:"format"`
	UseBFFRPC bool          `mapstructure:"use_bff_rpc" json:"use_bff_rpc"`
	MaxWait   time.Duration `mapstructure:"max_wait" json:"max_wait"`
}

type Orchestration struct {
	AutoContract bool          `mapstructure:"auto_contract" json:"auto_contract"`
	MaxWait      time.Duration `mapstructure:"max_wait" json:"max_wait"`
}

type Tools struct {
	SchemaVersion  string          `mapstructure:"schema_version" json:"schema_version"`
	MaxResultBytes int             `mapstructure:"max_result_bytes" json:"max_result_bytes"`
	DefaultTimeout time.Duration   `mapstructure:"default_timeout" json:"default_timeout"`
	RateLimit      RateLimit       `mapstructure:"rate_limit" json:"rate_limit"`
	Enabled        map[string]bool `mapstructure:"enabled" json:"enabled"`
	// Apps serves the MCP Apps data view (ui://) to hosts that render it; others keep getting plain results.
	Apps bool `mapstructure:"apps" json:"apps"`
	// Visualizations are local rendering hints by dataset; they win over the provider's own.
	Visualizations []VisualizationRule `mapstructure:"visualizations" json:"visualizations"`
}

// VisualizationRule suggests how to show one dataset's data (same fields as eunomia:visualization in a catalog).
type VisualizationRule struct {
	DatasetID string            `mapstructure:"dataset_id" json:"dataset_id"`
	Chart     string            `mapstructure:"chart" json:"chart,omitempty"`
	X         string            `mapstructure:"x" json:"x,omitempty"`
	Y         []string          `mapstructure:"y" json:"y,omitempty"`
	Title     string            `mapstructure:"title" json:"title,omitempty"`
	Unit      string            `mapstructure:"unit" json:"unit,omitempty"`
	Columns   []string          `mapstructure:"columns" json:"columns,omitempty"`
	Labels    map[string]string `mapstructure:"labels" json:"labels,omitempty"`
	Rows      string            `mapstructure:"rows" json:"rows,omitempty"`
}

type RateLimit struct {
	GlobalRPS float64 `mapstructure:"global_rps" json:"global_rps"`
	Burst     int     `mapstructure:"burst" json:"burst"`
}

type Store struct {
	Driver      string        `mapstructure:"driver" json:"driver"`
	DSN         string        `mapstructure:"dsn" json:"dsn" secret:"dsn"`
	RecordArgs  string        `mapstructure:"record_args" json:"record_args"`
	ProbeSample time.Duration `mapstructure:"probe_sample" json:"probe_sample"`
	Retention   Retention     `mapstructure:"retention" json:"retention"`
}

type Retention struct {
	InvocationsDays int `mapstructure:"invocations_days" json:"invocations_days"`
	StateDays       int `mapstructure:"state_days" json:"state_days"`
}

type Admin struct {
	Enabled      bool   `mapstructure:"enabled" json:"enabled"`
	Addr         string `mapstructure:"addr" json:"addr"`
	Token        string `mapstructure:"token" json:"token" secret:"true"`
	PublicProbes bool   `mapstructure:"public_probes" json:"public_probes"`
}

type Telemetry struct {
	Log     Log     `mapstructure:"log" json:"log"`
	Traces  Traces  `mapstructure:"traces" json:"traces"`
	Metrics Metrics `mapstructure:"metrics" json:"metrics"`
}

type Log struct {
	Level  string `mapstructure:"level" json:"level"`
	Format string `mapstructure:"format" json:"format"`
	Output string `mapstructure:"output" json:"output"`
}

type Traces struct {
	Enabled     bool    `mapstructure:"enabled" json:"enabled"`
	SampleRatio float64 `mapstructure:"sample_ratio" json:"sample_ratio"`
}

type Metrics struct {
	OTLP       bool `mapstructure:"otlp" json:"otlp"`
	Prometheus bool `mapstructure:"prometheus" json:"prometheus"`
}

type Startup struct {
	RequireConnector bool `mapstructure:"require_connector" json:"require_connector"`
}

// ToolNames is the closed tool list, in the order they are registered.
var ToolNames = []string{
	"connector_status", "list_providers", "list_datasets", "get_dataset_metadata",
	"negotiate_access", "get_negotiation", "list_agreements",
	"start_transfer", "get_transfer", "query_data_service", "stop_transfer",
}

// SetDefaults registers every key so that env overrides work through Unmarshal.
func SetDefaults(v *viper.Viper) {
	d := map[string]any{
		"server.name":                            "mcp-dsagent",
		"server.transport":                       "stdio",
		"server.shutdown_timeout":                "10s",
		"server.http.addr":                       "127.0.0.1:8090",
		"server.http.path":                       "/mcp",
		"server.http.allowed_origins":            []string{},
		"server.http.max_body_bytes":             1 << 20,
		"server.http.auth.mode":                  "bearer",
		"server.http.auth.tokens":                []string{},
		"server.http.auth.jwks_url":              "",
		"server.http.auth.issuer":                "",
		"server.http.auth.audience":              "",
		"server.http.insecure":                   false,
		"connector.base_url":                     "http://127.0.0.1:1100",
		"connector.api_version":                  "v1",
		"connector.auth.mode":                    "none",
		"connector.auth.header":                  "Authorization",
		"connector.auth.scheme":                  "Bearer",
		"connector.auth.token":                   "",
		"connector.auth.token_file":              "",
		"connector.auth.oidc.token_url":          "",
		"connector.auth.oidc.grant":              "client_credentials",
		"connector.auth.oidc.client_id":          "",
		"connector.auth.oidc.client_secret":      "",
		"connector.auth.oidc.client_secret_file": "",
		"connector.auth.oidc.username":           "",
		"connector.auth.oidc.password":           "",
		"connector.auth.oidc.password_file":      "",
		"connector.auth.oidc.scopes":             []string{},
		"connector.auth.oidc.refresh_skew":       "30s",
		"connector.tls.ca_file":                  "",
		"connector.tls.insecure_skip_verify":     false,
		"connector.timeouts.connect":             "3s",
		"connector.timeouts.request":             "15s",
		"connector.timeouts.dataplane":           "60s",
		"connector.retries.max_attempts":         3,
		"connector.retries.initial_backoff":      "200ms",
		"connector.breaker.failures":             5,
		"connector.breaker.window":               "30s",
		"connector.breaker.open_for":             "20s",
		"connector.dataplane_allowed_hosts":      []string{},
		"connector.peers":                        []map[string]any{},
		"tools.apps":                             true,
		"tools.visualizations":                   []map[string]any{},
		"connector.probe.interval":               "15s",
		"connector.probe.interval_when_down":     "5s",
		"connector.probe.failures_to_down":       3,
		"connector.probe.degraded_latency":       "2s",
		"catalog.cache_ttl":                      "60s",
		"catalog.max_limit":                      50,
		"catalog.include_raw_offers":             false,
		"negotiation.auto_verify":                true,
		"negotiation.max_wait":                   "120s",
		"negotiation.poll_initial":               "250ms",
		"negotiation.poll_max":                   "2s",
		"negotiation.initiator":                  "mcp",
		"transfer.format":                        "http+pull",
		"transfer.use_bff_rpc":                   false,
		"transfer.max_wait":                      "60s",
		"orchestration.auto_contract":            true,
		"orchestration.max_wait":                 "90s",
		"tools.schema_version":                   "1.4.0",
		"tools.max_result_bytes":                 65536,
		"tools.default_timeout":                  "150s",
		"tools.rate_limit.global_rps":            10.0,
		"tools.rate_limit.burst":                 20,
		"store.driver":                           "sqlite",
		"store.dsn":                              "file:mcp-dsagent.db?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)",
		"store.record_args":                      "redacted",
		"store.probe_sample":                     "5m",
		"store.retention.invocations_days":       30,
		"store.retention.state_days":             90,
		"admin.enabled":                          true,
		"admin.addr":                             "",
		"admin.token":                            "",
		"admin.public_probes":                    true,
		"telemetry.log.level":                    "info",
		"telemetry.log.format":                   "json",
		"telemetry.log.output":                   "stderr",
		"telemetry.traces.enabled":               false,
		"telemetry.traces.sample_ratio":          1.0,
		"telemetry.metrics.otlp":                 false,
		"telemetry.metrics.prometheus":           true,
		"startup.require_connector":              false,
	}
	for _, name := range ToolNames {
		d["tools.enabled."+name] = true
	}
	for k, val := range d {
		v.SetDefault(k, val)
	}
}

// Load reads configuration with precedence flags > env > file > defaults.
func Load(v *viper.Viper, file string) (*Config, error) {
	SetDefaults(v)
	v.SetConfigName("config")
	v.SetConfigType("yaml")
	v.AddConfigPath(".")
	v.AddConfigPath("$HOME/.config/mcp-dsagent")
	v.AddConfigPath("/etc/mcp-dsagent")
	if file != "" {
		v.SetConfigFile(file)
	}
	v.SetEnvPrefix("MCPDS")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	v.AutomaticEnv()
	if err := v.ReadInConfig(); err != nil {
		var nf viper.ConfigFileNotFoundError
		if file != "" || !errors.As(err, &nf) {
			return nil, fmt.Errorf("reading config: %w", err)
		}
	}
	var cfg Config
	hook := mapstructure.ComposeDecodeHookFunc(
		mapstructure.StringToTimeDurationHookFunc(),
		stringToSliceHook(),
		peersFromJSONHook(),
		jsonListHook(reflect.TypeOf([]VisualizationRule{}), "tools.visualizations"),
	)
	if err := v.Unmarshal(&cfg, viper.DecodeHook(hook)); err != nil {
		return nil, fmt.Errorf("decoding config: %w", err)
	}
	if cfg.Store.Driver == "sqlite" {
		// Lets a DSN given by env say $HOME/... (the Claude Desktop extension does).
		cfg.Store.DSN = os.ExpandEnv(cfg.Store.DSN)
	}
	if used := v.ConfigFileUsed(); used != "" {
		cfg.resolveRelativePaths(filepath.Dir(used))
	}
	if err := cfg.resolveSecretFiles(); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// stringToSliceHook splits comma-separated env values into string slices.
func stringToSliceHook() mapstructure.DecodeHookFunc {
	return func(f reflect.Type, t reflect.Type, data any) (any, error) {
		if f.Kind() != reflect.String || t != reflect.TypeOf([]string{}) {
			return data, nil
		}
		s := strings.TrimSpace(data.(string))
		if s == "" {
			return []string{}, nil
		}
		if strings.HasPrefix(s, "[") {
			var out []string
			if err := json.Unmarshal([]byte(s), &out); err == nil {
				return out, nil
			}
		}
		parts := strings.Split(s, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts, nil
	}
}

// peersFromJSONHook lets MCPDS_CONNECTOR_PEERS carry the peer list as JSON.
// jsonListHook lets a list setting come from the environment as a JSON array.
func jsonListHook(target reflect.Type, key string) mapstructure.DecodeHookFunc {
	return func(f reflect.Type, t reflect.Type, data any) (any, error) {
		if f.Kind() != reflect.String || t != target {
			return data, nil
		}
		var out []map[string]any
		if s := strings.TrimSpace(data.(string)); s != "" {
			if err := json.Unmarshal([]byte(s), &out); err != nil {
				return nil, fmt.Errorf("%s must be a JSON array: %w", key, err)
			}
		}
		return out, nil
	}
}

func peersFromJSONHook() mapstructure.DecodeHookFunc {
	return func(f reflect.Type, t reflect.Type, data any) (any, error) {
		if f.Kind() != reflect.String || t != reflect.TypeOf([]Peer{}) {
			return data, nil
		}
		return parsePeers(data.(string))
	}
}

// parsePeers reads connector.peers from a string: a JSON array, or the short form "alias=url,alias2=url2"
// (what the Claude Desktop extension form produces).
func parsePeers(raw string) ([]map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []map[string]any{}, nil
	}
	if strings.HasPrefix(raw, "[") {
		var out []map[string]any
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, fmt.Errorf("connector.peers must be a JSON array: %w", err)
		}
		return out, nil
	}
	var out []map[string]any
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == ';' }) {
		alias, url, ok := strings.Cut(strings.TrimSpace(item), "=")
		alias, url = strings.TrimSpace(alias), strings.TrimSpace(url)
		if !ok || alias == "" || url == "" {
			return nil, fmt.Errorf("connector.peers: %q is not alias=url", strings.TrimSpace(item))
		}
		out = append(out, map[string]any{"alias": alias, "url": url})
	}
	return out, nil
}

func readSecretFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading secret file %s: %w", path, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// resolveRelativePaths anchors file paths to the config file's folder, so the server works whatever folder an MCP
// client (Claude Desktop starts it in /) launches it from.
func (c *Config) resolveRelativePaths(dir string) {
	abs := func(p *string) {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(dir, *p)
		}
	}
	for _, p := range []*string{&c.Connector.Auth.TokenFile, &c.Connector.Auth.OIDC.ClientSecretFile,
		&c.Connector.Auth.OIDC.PasswordFile, &c.Connector.TLS.CAFile} {
		abs(p)
	}
	if c.Telemetry.Log.Output != "" && c.Telemetry.Log.Output != "stderr" && c.Telemetry.Log.Output != "stdout" {
		abs(&c.Telemetry.Log.Output)
	}
	if c.Store.Driver == "sqlite" {
		// file:<path>?params or a bare path; :memory: and absolute paths are left alone.
		dsn, prefix := c.Store.DSN, ""
		if strings.HasPrefix(dsn, "file:") {
			dsn, prefix = strings.TrimPrefix(dsn, "file:"), "file:"
		}
		path, query, _ := strings.Cut(dsn, "?")
		if path != "" && !strings.HasPrefix(path, ":memory:") && !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
			if query != "" {
				path += "?" + query
			}
			c.Store.DSN = prefix + path
		}
	}
}

func (c *Config) resolveSecretFiles() error {
	pairs := []struct {
		file string
		dst  *string
	}{
		{c.Connector.Auth.TokenFile, &c.Connector.Auth.Token},
		{c.Connector.Auth.OIDC.ClientSecretFile, &c.Connector.Auth.OIDC.ClientSecret},
		{c.Connector.Auth.OIDC.PasswordFile, &c.Connector.Auth.OIDC.Password},
	}
	for _, p := range pairs {
		if p.file == "" {
			continue
		}
		v, err := readSecretFile(p.file)
		if err != nil {
			return err
		}
		*p.dst = v
	}
	return nil
}

// Validate checks values that would otherwise fail late or insecurely.
// DefaultAdminAddr is where the console listens under stdio when admin.addr is empty.
const DefaultAdminAddr = "127.0.0.1:9464"

// AdminShared reports whether the console and admin API are served on the MCP HTTP listener.
func (c *Config) AdminShared() bool {
	return c.Admin.Enabled && c.Server.Transport == "http" && c.Admin.Addr == ""
}

// AdminAddr is the address of a separate admin listener, or "" when there is none.
func (c *Config) AdminAddr() string {
	switch {
	case !c.Admin.Enabled || c.AdminShared():
		return ""
	case c.Admin.Addr == "":
		return DefaultAdminAddr
	}
	return c.Admin.Addr
}

func (c *Config) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	switch c.Server.Transport {
	case "stdio", "http":
	default:
		add("server.transport must be stdio or http, got %q", c.Server.Transport)
	}
	if c.Server.Transport == "http" {
		switch c.Server.HTTP.Auth.Mode {
		case "bearer":
			if len(c.Server.HTTP.Auth.Tokens) == 0 && !c.Server.HTTP.Insecure {
				add("server.http.auth.tokens is empty: set tokens or server.http.insecure=true")
			}
		case "jwt":
			if c.Server.HTTP.Auth.JWKSURL == "" {
				add("server.http.auth.jwks_url is required with mode jwt")
			}
		case "none":
			if !c.Server.HTTP.Insecure {
				add("server.http.auth.mode=none requires server.http.insecure=true")
			}
		default:
			add("server.http.auth.mode must be bearer, jwt or none")
		}
	}
	if c.AdminShared() && c.Admin.Token == "" && !c.Server.HTTP.Insecure {
		add("admin.token is required when the console shares the MCP listener: set it, give admin.addr its own " +
			"address or set server.http.insecure=true")
	}
	if u, err := url.Parse(c.Connector.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		add("connector.base_url must be an absolute URL, got %q", c.Connector.BaseURL)
	}
	switch c.Connector.Auth.Mode {
	case "none":
	case "static":
		if c.Connector.Auth.Token == "" {
			add("connector.auth.token (or token_file) is required with mode static")
		}
	case "oidc":
		o := c.Connector.Auth.OIDC
		if o.TokenURL == "" || o.ClientID == "" {
			add("connector.auth.oidc.token_url and client_id are required with mode oidc")
		}
		if o.Grant == "password" && (o.Username == "" || o.Password == "") {
			add("connector.auth.oidc.username and password are required with grant password")
		}
	default:
		add("connector.auth.mode must be none, static or oidc")
	}
	for i, p := range c.Connector.Peers {
		if p.Alias == "" {
			add("connector.peers[%d].alias is required", i)
		}
		if p.DID == "" && p.URL == "" {
			add("connector.peers[%d] needs did or url", i)
		}
	}
	for i, r := range c.Tools.Visualizations {
		if r.DatasetID == "" {
			add("tools.visualizations[%d].dataset_id is required", i)
		}
		switch r.Chart {
		case "", "table", "bar", "line", "scatter":
		default:
			add("tools.visualizations[%d].chart must be table, bar, line or scatter", i)
		}
	}
	switch c.Store.Driver {
	case "sqlite", "postgres":
	default:
		add("store.driver must be sqlite or postgres")
	}
	switch c.Store.RecordArgs {
	case "full", "redacted", "hash_only":
	default:
		add("store.record_args must be full, redacted or hash_only")
	}
	if c.Transfer.Format != "http+pull" {
		add("transfer.format only supports http+pull")
	}
	if c.Tools.MaxResultBytes < 1024 {
		add("tools.max_result_bytes must be >= 1024")
	}
	for name := range c.Tools.Enabled {
		if !isTool(name) {
			add("tools.enabled.%s is not a known tool", name)
		}
	}
	return errors.Join(errs...)
}

func isTool(name string) bool {
	for _, n := range ToolNames {
		if n == name {
			return true
		}
	}
	return false
}

// ToolEnabled reports whether a tool is on the allowlist.
func (c *Config) ToolEnabled(name string) bool {
	on, ok := c.Tools.Enabled[name]
	return !ok || on
}

// Masked returns the effective config as a generic map with secrets replaced.
func (c *Config) Masked() map[string]any {
	b, _ := json.Marshal(c)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	maskWalk(reflect.TypeOf(*c), m)
	return m
}

func maskWalk(t reflect.Type, m map[string]any) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		key := strings.Split(f.Tag.Get("json"), ",")[0]
		val, ok := m[key]
		if !ok {
			continue
		}
		switch f.Tag.Get("secret") {
		case "true":
			m[key] = maskValue(val)
			continue
		case "dsn":
			if s, ok := val.(string); ok {
				m[key] = MaskDSN(s)
			}
			continue
		}
		if f.Type.Kind() == reflect.Struct {
			if sub, ok := val.(map[string]any); ok {
				maskWalk(f.Type, sub)
			}
		}
	}
}

func maskValue(v any) any {
	switch x := v.(type) {
	case string:
		if x == "" {
			return ""
		}
		return "[redacted]"
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = "[redacted]"
		}
		return out
	}
	return v
}

// MaskDSN hides the password of a URL-style DSN.
func MaskDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil {
		return dsn
	}
	if _, has := u.User.Password(); has {
		u.User = url.UserPassword(u.User.Username(), "redacted")
	}
	return u.String()
}

// Sources reports, for every key, whether it comes from env, file or default.
func Sources(v *viper.Viper) map[string]string {
	out := map[string]string{}
	keys := v.AllKeys()
	sort.Strings(keys)
	for _, k := range keys {
		env := "MCPDS_" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(k))
		switch {
		case os.Getenv(env) != "":
			out[k] = "env"
		case v.InConfig(k):
			out[k] = "file"
		default:
			out[k] = "default"
		}
	}
	return out
}
