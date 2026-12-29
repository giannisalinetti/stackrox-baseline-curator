# Sprint 3 — snapshot investigation

The snapshot example below takes a [collector report](collector.md), not the sanitized output of [replay](replay.md). It does not call Central, publish to Git, or change a baseline. See [live collection and publication](publication.md) for the other mode. To exercise the real ADK runner using local test doubles, run:

```sh
go test -count=1 -v ./cmd/curator ./internal/investigate
```

The first build downloads Go dependencies. Tests need no inference credentials. The CLI test uses a local TLS server; the investigator tests simulate a learned entry opposed by an explicit exclusion, missing coverage, fabricated claims, budget exhaustion and a failed provider. These tests check orchestration and validation, not model accuracy.

## Run with an inference service

Build with Go 1.26.11 or later. Set CURATOR_MODEL to the served model ID and CURATOR_INFERENCE_URL to the model’s OpenAI-compatible inference endpoint. Include the routing prefix and API version; the curator appends `/chat/completions`. For example, from a worker with cluster DNS:

```sh
go build -o curator ./cmd/curator
export CURATOR_MODEL='your-served-model'
export CURATOR_INFERENCE_URL='https://inference.models.svc:8443/v1'
work=$(mktemp -d)
./curator analyze -snapshot internal/review/testdata/complete.json -out "$work/review"
cat "$work/review/analysis.md"
```

Inject CURATOR_MODEL_TOKEN for bearer authentication if required. Add `-ca /path/to/ca.pem` for private trust roots. Do not put credentials in the snapshot. The model must return plain JSON in a single non-streaming text response.

- Production defaults to `-provider openshift-ai` and requires an HTTPS service hostname ending in .svc or .svc.cluster.local. Use a trusted internal vLLM or llm-d route. Redirects and production HTTP proxies are disabled. Enforce egress restrictions and trusted configuration in OpenShift; a DNS suffix alone does not guarantee local processing.
- Only for authorized **non-production** snapshots: `-non-production -provider openai` uses OPENAI_API_KEY; `-non-production -provider anthropic` uses ANTHROPIC_API_KEY. Both use CURATOR_MODEL and fixed provider URLs. The flag is an operator assertion, not data classification. The provider receives identifiers, port, protocol, timestamps, membership, source pointers and any reverse row. There is no automatic fallback.
- The worker makes at most one request per row, with `-max-calls 100` by default, a 30-second request deadline, 10-minute run deadline, 8 KiB case limit, 512 requested output tokens (4,096 including adaptive thinking for Claude Opus 5.6) and 64 KiB response limit. No automatic retries. Increase the call limit deliberately for larger captures.

## What to review

One custom Google ADK Go agent runs in a fresh in-memory session. Go supplies only a typed snapshot lookup and its reverse row, plus a local reference note on [ATT&CK T1571](https://attack.mitre.org/techniques/T1571/). It never treats a port number as proof of the application protocol. There are no model-selected network tools. The model selects a signal, confidence and follow-up from a closed vocabulary. Go verifies the IDs and membership, then renders explanations from templates rather than embedding arbitrary model text.

The Markdown report lists factual mismatches even without inference. In the complete fixture, the API learns TCP 443 while the database forbids the reverse entry. These are two views of one relationship. Investigate stale state and workload intent before inferring poisoning. On the partial capture, database membership is unknown; no prior result is reused.

The evidence JSON adds an investigation section. Collection and investigation completeness are independent. Incomplete coverage, inference errors, invalid output and exhausted budgets produce nonzero status; inspect the report for unassessed rows. The investigator itself defers decisions. The [Sprint 5 planner](reconciliation.md) can propose exclusions for a complete, corroborated mismatch. A single suspicious row cannot trigger a proposal.

Remaining work includes richer workload and alert context, broader local reference coverage, provider validation against deployed models and testing supported recommendations against verified Central semantics.

## Container logs

`curator analyze` streams timestamped key=value events to **stdout** by default. Filter by `run` and `flow` to correlate an agent action with a review row. Logs include the provider and configured model, snapshot coverage, baseline mismatches, per-call progress, HTTP status, token counts when reported by the provider, elapsed time, validation results, and final review counts. Use `-quiet` to keep warnings and suppress progress. CLI usage and fatal errors go to stderr.

Requests, raw responses, thinking blocks, credentials and workload names are not logged. Keep the output directory name free of sensitive information because its path appears in the log. Reports remain in the output directory; logging does not change the proposal.
