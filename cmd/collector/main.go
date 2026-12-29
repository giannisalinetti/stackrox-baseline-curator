// Command collector writes a scoped Central evidence snapshot to stdout.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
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
	addr := strings.TrimSpace(os.Getenv("ROX_CENTRAL_ADDRESS"))
	if !strings.Contains(addr, "://") {
		addr = "https://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("ROX_CENTRAL_ADDRESS must be an HTTPS host[:port]")
	}
	token := strings.TrimSpace(os.Getenv("ROX_READ_TOKEN"))
	if token == "" {
		return errors.New("ROX_READ_TOKEN is required")
	}
	tr, err := centralTransport(u.Hostname(), ca, serverName)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	report, err := central.Collect(ctx, tr, "https://"+u.Host, token, opt)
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

func centralTransport(host, ca, serverName string) (*http.Transport, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if serverName != "" {
		if host != "127.0.0.1" && host != "::1" && host != "localhost" {
			return nil, errors.New("-tls-server-name requires a loopback Central address")
		}
		tr.Proxy = nil
	}
	tr.TLSClientConfig = &tls.Config{ServerName: serverName}
	if ca != "" {
		pem, err := os.ReadFile(ca)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid CA bundle")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	return tr, nil
}
