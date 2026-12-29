// Command curator investigates an existing collector snapshot.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/investigate"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "analyze" {
		return errors.New("usage: curator analyze -snapshot FILE -out NEW_DIRECTORY")
	}
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	quiet := fs.Bool("quiet", false, "show warnings and errors only")
	input := fs.String("snapshot", "", "collector JSON")
	out := fs.String("out", "", "new private report directory")
	limit := fs.Int("max-calls", 100, "maximum model calls per capture")
	nonprod := fs.Bool("non-production", false, "allow hosted inference for non-production data only")
	provider := fs.String("provider", "openshift-ai", "openshift-ai, openai or anthropic")
	ca := fs.String("ca", "", "additional trusted inference CA bundle (PEM)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *input == "" || *out == "" || *limit < 1 || fs.NArg() != 0 {
		return errors.New("require -snapshot, -out and a positive call budget")
	}
	if _, err := os.Lstat(*out); !os.IsNotExist(err) {
		return errors.New("output must be a new directory")
	}
	tokenVar := map[string]string{"openshift-ai": "CURATOR_MODEL_TOKEN", "openai": "OPENAI_API_KEY", "anthropic": "ANTHROPIC_API_KEY"}
	cfg := investigate.Config{Provider: *provider, NonProduction: *nonprod, Model: os.Getenv("CURATOR_MODEL"), InferenceURL: os.Getenv("CURATOR_INFERENCE_URL"), Token: os.Getenv(tokenVar[*provider])}
	if *ca != "" {
		data, err := os.ReadFile(*ca)
		if err != nil || len(data) == 0 {
			return errors.New("cannot read inference CA bundle")
		}
		cfg.CA = data
	}
	m, err := investigate.NewModel(cfg)
	if err != nil {
		return err
	}
	started := time.Now()
	level := slog.LevelInfo
	if *quiet {
		level = slog.LevelWarn
	}
	log := slog.New(slog.NewTextHandler(stdout, &slog.HandlerOptions{Level: level})).With("provider", cfg.Provider, "model", cfg.Model)
	log.Info("Loading snapshot", "max_calls", *limit)
	e, err := review.Load(*input)
	if err != nil {
		return err
	}
	log = log.With("run", e.Metadata.RunID)
	log.Info("Inventory ready", "deployments", len(e.Deployments), "flows", len(e.Flows), "collection_complete", e.Complete)
	if !e.Complete {
		log.Warn("Partial snapshot", "graph_available", e.GraphAvailable, "inventory_complete", e.InventoryComplete, "collector_issues", e.IssueCount)
	}
	ctx, cancel := context.WithTimeout(investigate.WithLogger(context.Background(), log), 10*time.Minute)
	defer cancel()
	report, err := investigate.Run(ctx, e, m, *limit)
	report.Provider, report.Model = cfg.Provider, cfg.Model
	if err != nil && report.Calls == 0 {
		return err
	}
	log.Info("Writing review", "directory", *out)
	writeErr := e.Write(*out, report.Markdown(e), report)
	if writeErr != nil && !errors.Is(writeErr, review.ErrPartial) {
		return writeErr
	}
	suspicious, unassessed := report.Counts()
	log.Info("Review written", "directory", *out, "calls", report.Calls, "suspicious", suspicious, "uncertain", len(report.Findings)-suspicious-unassessed, "unassessed", unassessed, "deferred", len(report.Findings), "investigation_complete", report.Complete, "elapsed", time.Since(started).Round(time.Millisecond))
	if writeErr != nil {
		return writeErr
	}
	if err != nil {
		return err
	}
	if !report.Complete {
		return errors.New("incomplete investigation: see analysis.md")
	}
	return nil
}
