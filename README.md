# StackRox Baseline Curator

StackRox Baseline Curator helps operations and security teams review traffic learned by Red Hat Advanced Cluster Security for Kubernetes (RHACS). A connection in a learned baseline is not necessarily legitimate: malicious traffic may have been present during discovery.

The planned workflow is to reassess the network graph and native baselines on each run, publish evidence and recommendations for Git review, and apply only changes approved by a human through a protected merge.

**Sprint 1 delivers the Go collector.** It captures deployment inventory, graph observations and optional native baselines as JSON. It does not classify traffic, publish to Git or submit baseline changes. Live collection and offline replay were verified against RHACS 5.0.2. See the [validation results and limits](docs/collector.md#live-validation--rhacs-502).

## Build and test

Use Go 1.26.11 or later. Tests run against a local TLS server and require no Central credentials, Kubernetes cluster or model API.

```sh
go test ./...
go build -o curator ./cmd/curator
go build -o stackrox-collector ./cmd/collector
./stackrox-collector -help
```

## Sprint 2: review a snapshot offline

Try the [offline replay demo](docs/replay.md) with synthetic data. No Central connection or model is required.

```sh
work=$(mktemp -d)
go run ./cmd/replay internal/review/testdata/complete.json "$work/review"
cat "$work/review/analysis.md"
```

Replay writes a Markdown report, sanitized evidence (`evidence.json`) and a [versioned proposal](docs/proposal.schema.json) (`recommendations.yaml`) to a new directory. It compares observed connections with baseline entries, including peers of quiet deployments. Replay does not invoke a model and always defers decisions.

To see how a missing baseline affects the report, use `partial.json` instead of `complete.json` and choose a new output directory. Replay writes the report and exits 1. Missing membership is **unknown**, not evidence that a peer was excluded.

## Sprint 3: investigate a snapshot

[Run the ADK investigator](docs/investigation.md) to review observed forbidden peers and opposing baseline entries. The Go validator checks model claims against the snapshot. Findings are advisory; all baseline actions still defer. Automated tests use simulated responses. A live Claude Opus 5.6 run on the synthetic snapshot flagged both sides of one mismatch and deferred all five decisions.

## Sprint 4: run on OpenShift and publish a review

For the non-production workshop, use the [Anthropic configuration](docs/publication.md#anthropic-workshop). It uses Claude Opus 5.6 with an OpenShift Secret and needs no OpenShift AI endpoint.

`curator analyze` accepts a saved snapshot or a live cluster. Add `-publish owner/repository` to open a PR in a **private** GitHub review repository with protected `main`. Without that flag, the review stays local. The [OpenShift runbook](docs/publication.md) covers the image, a suspended daily CronJob, manual Jobs, credentials and retries. No apply or merge operation is implemented.

## Capture a network graph

Set `ROX_CENTRAL_ADDRESS` to the Central HTTPS hostname with optional port. Inject a scoped, read-only RHACS API token as `ROX_READ_TOKEN`. Use `-ca /path/to/ca.pem` if Central uses a private CA.

```sh
umask 077
./stackrox-collector -cluster "$CLUSTER_ID" -namespace shop -lookback 24h > shop.json
```

Replace `$CLUSTER_ID` with a cluster ID or unique name and `shop` with the namespace to review. Omit `-namespace` for cluster-wide collection. The default lookback is 24 hours. Use `-since` with an RFC3339 timestamp instead for a fixed start time.

**The default run intentionally exits 1 with a partial snapshot.** Inspect `issues` in the JSON. Baseline reads are disabled because Central can initialize missing baselines even on a GET. Only add `-allow-baseline-initialization` if that side effect is acceptable. A complete capture exits 0; a fatal setup error may produce no JSON.

Keep snapshots private and out of Git. They contain workload identities and network topology.

## Documentation

- [Collector runbook](docs/collector.md) — permissions, API behavior and live checks
- [Specification and roadmap](SPEC.md) — requirements and sprint goals
- [Architecture](docs/architecture.md) — planned analysis, review and apply workflow
- [Agent capabilities](AGENT_SKILLS.md) — responsibilities and safety boundaries

## License

[Apache License 2.0](LICENSE)
