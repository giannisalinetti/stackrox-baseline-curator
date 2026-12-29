// Command curator investigates a live Central inventory or a saved snapshot.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/central"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/desired"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/investigate"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/publish"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string, stdout io.Writer) error {
	if len(args) > 0 && args[0] == "reconcile" {
		fs := flag.NewFlagSet("reconcile", flag.ContinueOnError)
		once := fs.Bool("once", false, "one offline cycle")
		dry := fs.Bool("dry-run", false, "preview only; no Central or Git connections")
		root := fs.String("root", ".", "review checkout")
		base := fs.String("base", "", "protected base checkout for ownership diff")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if !*once || !*dry || *root == "" || fs.NArg() != 0 {
			return errors.New("only reconcile --once --dry-run [--root DIR] [--base DIR] is supported")
		}
		return desired.Preview(*root, *base, stdout)
	}
	if len(args) == 0 || args[0] != "analyze" {
		return errors.New("usage: curator analyze (-snapshot FILE | -cluster NAME_OR_ID) -out NEW_DIRECTORY | curator reconcile --once --dry-run")
	}
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	quiet := fs.Bool("quiet", false, "show warnings and errors only")
	input := fs.String("snapshot", "", "collector JSON")
	cluster := fs.String("cluster", "", "live Central cluster name or ID")
	ns := fs.String("namespace", "", "exact namespace for live collection")
	lookback := fs.Duration("lookback", 24*time.Hour, "live collection window")
	since := fs.String("since", "", "RFC3339 live collection lower bound")
	centralCA := fs.String("central-ca", "", "Central CA bundle (PEM)")
	serverName := fs.String("tls-server-name", "", "Central certificate name for local port-forward")
	baselines := fs.Bool("allow-baseline-initialization", false, "read native baselines; Central may initialize missing entries")
	branch := fs.String("branch", "main", "protected GitHub review branch")
	repo := fs.String("publish", "", "private GitHub review repository (owner/name)")
	out := fs.String("out", "", "new private report directory")
	limit := fs.Int("max-calls", 100, "maximum model calls per capture")
	nonprod := fs.Bool("non-production", false, "allow hosted inference for non-production data only")
	provider := fs.String("provider", "openshift-ai", "openshift-ai, openai or anthropic")
	ca := fs.String("ca", "", "additional trusted inference CA bundle (PEM)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if (*input == "") == (*cluster == "") || *out == "" || *limit < 1 || fs.NArg() != 0 {
		return errors.New("require exactly one of -snapshot or -cluster, -out and a positive call budget")
	}
	var liveFlag, explicitLookback bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "lookback":
			explicitLookback = true
			liveFlag = true
		case "namespace", "since", "central-ca", "tls-server-name", "allow-baseline-initialization":
			liveFlag = true
		}
	})
	if *input != "" && liveFlag {
		return errors.New("live collection flags cannot modify a snapshot")
	}
	if *lookback <= 0 || explicitLookback && *since != "" {
		return errors.New("use either -since or a positive -lookback")
	}
	var publisher *publish.GitHub
	if *repo != "" {
		var err error
		publisher, err = publish.NewBranch(*repo, os.Getenv("CURATOR_GITHUB_TOKEN"), *branch)
		if err != nil {
			return err
		}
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
	var e review.Evidence
	if *input != "" {
		log.Info("Loading snapshot", "max_calls", *limit)
		e, err = review.Load(*input)
	} else {
		start := started.Add(-*lookback)
		if *since != "" {
			start, err = time.Parse(time.RFC3339, *since)
			if err != nil {
				return errors.New("invalid -since timestamp")
			}
		}
		log.Info("Collecting Central evidence", "since", start.UTC(), "baseline_reads", *baselines)
		snapshot, collectErr := central.CollectConfigured(context.Background(), central.Options{Cluster: *cluster, Namespace: *ns, Since: start, Baselines: *baselines}, *centralCA, *serverName)
		if collectErr != nil {
			return collectErr
		}
		e, err = review.Build(snapshot)
	}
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
	capture := desired.Capture{Evidence: e, Investigation: &report}
	proposal, planErr := capture.Draft()
	if planErr != nil {
		return planErr
	}
	plan, planErr := capture.Plan(proposal)
	if planErr != nil {
		return planErr
	}
	bundle, planErr := e.RenderProposal(report.ReviewMarkdown(e, proposal), report, proposal)
	if planErr != nil {
		return planErr
	}
	proposed := 0
	for _, d := range proposal.Spec.Recommendations {
		if d.Action == "exclude" {
			proposed++
		}
	}
	if writeErr := bundle.Write(*out); writeErr != nil {
		return writeErr
	}
	for path, m := range plan {
		data, writeErr := m.YAML()
		if writeErr != nil {
			return writeErr
		}
		dest := filepath.Join(*out, path)
		if writeErr = os.MkdirAll(filepath.Dir(dest), 0700); writeErr != nil {
			return writeErr
		}
		if writeErr = os.WriteFile(dest, data, 0600); writeErr != nil {
			return writeErr
		}
	}
	suspicious, unassessed := report.Counts()
	log.Info("Review written", "directory", *out, "calls", report.Calls, "suspicious", suspicious, "uncertain", len(report.Findings)-suspicious-unassessed, "unassessed", unassessed, "proposed_exclusions", proposed, "deferred", len(report.Findings)-proposed, "investigation_complete", report.Complete, "elapsed", time.Since(started).Round(time.Millisecond))
	if publisher != nil {
		jobUID := ""
		if *cluster != "" {
			jobUID = os.Getenv("CURATOR_JOB_UID")
		}
		pubCtx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
		defer stop()
		log.Info("Publishing private review")
		n, pubErr := publisher.PublishPlan(pubCtx, e.Metadata, bundle, jobUID, plan)
		if pubErr != nil {
			return fmt.Errorf("review publication: %w", pubErr)
		}
		log.Info("Review available", "pull_request", fmt.Sprintf("https://github.com/%s/pull/%d", *repo, n))
	}
	if !e.Complete {
		return review.ErrPartial
	}
	if err != nil {
		return err
	}
	if !report.Complete {
		return errors.New("incomplete investigation: see analysis.md")
	}
	return nil
}
