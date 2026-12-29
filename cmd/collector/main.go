// Command collector writes a scoped Central evidence snapshot to stdout.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/central"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	var opt central.Options
	var since, until, ca, serverName string
	var lookback time.Duration
	flag.StringVar(&opt.Cluster, "cluster", "", "exact cluster name or ID (required)")
	flag.StringVar(&opt.Namespace, "namespace", "", "optional namespace")
	flag.StringVar(&since, "since", "", "RFC3339 lower bound")
	flag.StringVar(&until, "until", "", "historical end (unsupported by Central graph)")
	flag.DurationVar(&lookback, "lookback", 0, "positive duration; default 24h")
	flag.StringVar(&ca, "ca", "", "additional trusted PEM CA bundle")
	flag.StringVar(&serverName, "tls-server-name", "", "expected Central certificate DNS name for a local port-forward")
	flag.BoolVar(&opt.Baselines, "allow-baseline-initialization", false, "fetch native baselines; Central may initialize missing ones")
	flag.Parse()
	if flag.NArg() != 0 || until != "" {
		return errors.New("unexpected arguments or unsupported historical end: graph supports since only")
	}
	explicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "lookback" {
			explicit = true
		}
	})
	if !explicit {
		lookback = 24 * time.Hour
	}
	if lookback <= 0 || explicit && since != "" {
		return errors.New("use either -since or a positive -lookback")
	}
	opt.Since = time.Now().UTC().Add(-lookback)
	if since != "" {
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return err
		}
		opt.Since = t
	}
	report, err := central.CollectConfigured(context.Background(), opt, ca, serverName)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(os.Stdout).Encode(report); err != nil {
		return err
	}
	if !report.Complete {
		return errors.New("partial snapshot: see issues in JSON")
	}
	return nil
}
