// Command mcp-dsagent is an MCP server mediating between LLM agents and an Eunomia ds-agent.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/eunomia-upm/mcp-dsagent/internal/app"
	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/eval"
	"github.com/eunomia-upm/mcp-dsagent/internal/store"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := root().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	v := viper.New()
	var cfgFile string
	cmd := &cobra.Command{Use: "mcp-dsagent", Short: "MCP mediation layer over the Eunomia ds-agent", SilenceUsage: true}
	cmd.PersistentFlags().StringVarP(&cfgFile, "config", "c", os.Getenv("MCPDS_CONFIG"),
		"config file (default $MCPDS_CONFIG, else ./config.yaml)")

	load := func() (*config.Config, error) { return config.Load(v, cfgFile) }

	serve := &cobra.Command{Use: "serve", Short: "Run the MCP server", RunE: func(c *cobra.Command, _ []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		a, err := app.Build(ctx, cfg, version)
		if err != nil {
			return err
		}
		return a.Run(ctx)
	}}
	serve.Flags().String("transport", "", "stdio or http (overrides server.transport)")
	serve.Flags().String("base-url", "", "consumer ds-agent URL (overrides connector.base_url)")
	_ = v.BindPFlag("server.transport", serve.Flags().Lookup("transport"))
	_ = v.BindPFlag("connector.base_url", serve.Flags().Lookup("base-url"))

	migrate := &cobra.Command{Use: "migrate", Short: "Apply store migrations", RunE: func(c *cobra.Command, _ []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s, err := store.Open(ctx, cfg.Store.Driver, cfg.Store.DSN)
		if err != nil {
			return err
		}
		defer s.Close()
		fmt.Fprintln(os.Stderr, "migrations applied:", cfg.Store.Driver, config.MaskDSN(cfg.Store.DSN))
		return nil
	}}

	cfgCmd := &cobra.Command{Use: "config", Short: "Configuration helpers"}
	var withSources bool
	printCmd := &cobra.Command{Use: "print", Short: "Print the effective config with secrets masked", RunE: func(c *cobra.Command, _ []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		out := map[string]any{"config": cfg.Masked()}
		if withSources {
			out["sources"] = config.Sources(v)
		}
		enc := json.NewEncoder(c.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}}
	printCmd.Flags().BoolVar(&withSources, "sources", false, "also show where each key comes from")
	cfgCmd.AddCommand(printCmd)

	ver := &cobra.Command{Use: "version", Run: func(c *cobra.Command, _ []string) { fmt.Fprintln(c.OutOrStdout(), version) }}

	cmd.AddCommand(serve, migrate, cfgCmd, ver, eval.Command(version), eval.ToolCommand())
	return cmd
}
