# Sprint 4 — OpenShift execution and GitHub review

The analysis Job runs `curator analyze`. It reads a saved collector JSON **or** collects from Central in memory, runs the [investigator](investigation.md), writes a private review directory, and optionally opens a GitHub PR. It never merges, runs Git content, or sends a baseline update.

## Local smoke test

Build with Go 1.26.11 or later. These tests use local TLS fixtures and an in-memory GitHub API stand-in. They do not need credentials:

```sh
go test -count=1 -v ./cmd/curator ./internal/publish
go build -o curator ./cmd/curator
./curator analyze -help
```

With a configured internal inference service and scoped Central read token, run from a worker with cluster DNS:

```sh
work=$(mktemp -d)
./curator analyze -cluster "$CLUSTER_ID" -namespace stackrox -lookback 24h \
  -central-ca "$CENTRAL_CA" -ca "$INFERENCE_CA" \
  -allow-baseline-initialization -max-calls 250 -out "$work/review"
```

**Opt-in side effect:** the example and CronJob allow Central to initialize missing baselines on GET. Remove that flag for strictly non-mutating reads; membership will be unknown and the report partial. See [collector behavior](collector.md). Omit the namespace for cluster-wide collection. Replace `-lookback` with `-since` for a fixed RFC3339 lower bound. Central TLS trust and model TLS trust are separate.

## Publish a private review

1. Use a separate **private GitHub.com repository** with an initial commit on the protected review branch (default `main`; set `-branch` or `REVIEW_BRANCH` in the ConfigMap). Do not use the public source repository. Limit access and retention: sanitized reports still contain topology identifiers. Require human approvals, block direct pushes and bypass, and invalidate stale reviews. The publisher checks repository identity, private visibility and the protected flag, not the full review policy.
2. Scope the publisher credential to that repository (metadata read, contents and pull requests read/write). Enforce branch restrictions at the Git host, not just in the CLI. Keep this identity out of approver and bypass groups. Never inject a Central write credential. Do not run privileged workflows against PR-controlled code.
3. Inject `CURATOR_GITHUB_TOKEN` and add `-publish owner/private-repo`. For a first test, use synthetic input with the model configured as in the [investigation guide](investigation.md):

```sh
work=$(mktemp -d)
./curator analyze -snapshot internal/review/testdata/complete.json \
  -out "$work/review" -publish "$REVIEW_REPOSITORY"
```

Repeat with a new output directory to test reuse. Review the PR URL in stdout. There is no need for Git, a checkout or a persistent volume inside the image. Publication uses the [GitHub Git data API](https://docs.github.com/en/rest/git/trees) and [pull requests API](https://docs.github.com/en/rest/pulls/pulls).

## Anthropic workshop

For non-production workshop data, use the [Anthropic overlay](../deploy/anthropic/kustomization.yaml) **instead of** the local inference manifests below. Both use the same image. The overlay selects `-provider=anthropic -non-production` and `claude-opus-5-6` for both manual and scheduled Jobs. It requires neither CURATOR_INFERENCE_URL nor a model CA. Allow HTTPS to api.anthropic.com and api.github.com in addition to DNS and Central. Each call sends a scoped flow and any captured reverse row, including identifiers, to Anthropic. Never use this overlay on production data.

Select a dedicated workshop project and prepare the private repository and registry image as described below. To create all three Secrets together, copy the [Secret template](../deploy/anthropic/secrets.yaml.example) and edit only the Git-ignored copy. Replace the placeholders with plain text, not base64. Kustomize does not include either file.

```sh
install -m 600 deploy/anthropic/secrets.yaml.example deploy/anthropic/secrets.yaml
# Edit the copy before creating the Secrets.
oc create -f deploy/anthropic/secrets.yaml
```

Alternatively, if you already provisioned `curator-central` and `curator-github` (each with key `token`), create only the Anthropic Secret from the environment or a hidden Bash prompt:

```bash
set +x
if [[ -z ${ANTHROPIC_API_KEY:-} ]]; then
  read -rs -p 'Anthropic API key: ' ANTHROPIC_API_KEY
  printf '\n'
fi
printf %s "${ANTHROPIC_API_KEY:?missing API key}" |
  oc create secret generic curator-anthropic --from-file=api-key=/dev/stdin
unset ANTHROPIC_API_KEY
```

After either method, create the trust bundle and render the workshop manifests:

```sh
oc create configmap curator-trust --from-file=central.pem="$CENTRAL_CA"
work=$(mktemp -d)
oc kustomize deploy/anthropic > "$work/workshop.yaml"
```

In the rendered file replace the image, cluster ID and private review repository placeholders. Check the target namespace, Central address and baseline initialization opt-in before running. Set CURATOR_MAX_CALLS to the desired **per-Pod** budget (default 250). A lower budget can leave unassessed rows and a nonzero exit. The schedule starts suspended and Job retries are disabled to limit repeat charges. A new manual run can incur new charges.

```sh
oc apply -f "$work/workshop.yaml"
job="baseline-curator-$(date +%s)"
oc create job "$job" --from=cronjob/baseline-curator
oc logs -f "job/$job"
```

Check the PR, coverage, latency and usage before enabling the schedule. Do not apply the base configuration over this overlay.

## OpenShift Jobs

Build the [Containerfile](../Containerfile) from the repository root and push to your chosen registry. Pin the resulting digest in a local copy of the [CronJob](../deploy/openshift/cronjob.yaml). The sample uses a placeholder image and **starts suspended**. Use a dedicated namespace with egress restricted to DNS, Central, local inference and the approved GitHub API path.

```sh
docker build -f Containerfile -t "$IMAGE" .
docker push "$IMAGE"
```

In that namespace, configure a copy of [settings.yaml](../deploy/openshift/settings.yaml). Use an internal HTTPS model service with its versioned API prefix. Set TARGET_NAMESPACE explicitly; an empty value means cluster-wide. Size the model call budget for the number of deployment-relative rows and the ten-minute investigation deadline. The example runs at 03:00 UTC and allows 250 calls. The Job deadline includes collection, investigation and publication.

Provision separate Secrets named `curator-central`, `curator-github`, and optionally `curator-inference`, each with a `token` key. Use a secret manager or protected files; never put tokens in manifests. Use public CA bundles, not private keys, for both trust files. With the desired OpenShift project selected:

```sh
oc create configmap curator-trust --from-file=central.pem="$CENTRAL_CA" --from-file=inference.pem="$INFERENCE_CA"
oc apply -f settings.yaml
oc apply -f cronjob.yaml
job="baseline-curator-$(date +%s)"
oc create job "$job" --from=cronjob/baseline-curator
oc logs -f "job/$job"
oc get job "$job"
```

The manual Job uses the suspended CronJob's exact template. Check the three PR files and coverage before enabling the schedule:

```sh
oc patch cronjob baseline-curator --type=merge -p '{"spec":{"suspend":false}}'
```

Keep the managed manifest in sync with this choice. `Forbid` prevents overlapping scheduled runs, not independently created manual Jobs. Pods use an arbitrary non-root UID, read-only root filesystem, separate credentials, no mounted Kubernetes API token and memory-backed temporary output.

## Failure and retry semantics

- **analysis.md**, **evidence.json** and **recommendations.yaml** from the in-memory renderer are committed under `reports/<cluster-id>/<namespace-or-_all>/<run-id>/`. Existing disk files are never uploaded.
- A saved snapshot uses its normalized run ID. Live OpenShift Pods use the Job controller UID from the downward API so replacement Pods target the same branch despite a fresh capture. A new manual Job is a new run. Outside Kubernetes, a fresh live capture gets a new ID unless the caller supplies the same unique `CURATOR_JOB_UID` for retries.
- The publisher looks for the exact review branch under `curator/` before creating a ref. An open PR is reused without replacing the original evidence or reviewer edits. A closed PR is never reopened. Retry can repeat inference; the first published review remains authoritative for that Job.
- A single commit includes the three reports plus any [proposed peer declarations](reconciliation.md). The publisher reads existing declarations from the pinned base tree and preserves unrelated peers. The publisher only creates refs. If a previous attempt left a branch without a PR, recovery requires the same tree and protected parent. If the branch diverged, the result is ambiguous or a concurrent writer won, the command fails without overwriting anything. Inspect the branch and retry with the same input or start a new review deliberately.
- Partial reports are published for investigation when possible, then the command exits nonzero. A failed Job may therefore have an open PR. A fatal collection error may produce no report. A successful PR is not approval or remediation. No real repository or cluster credentials are needed for the automated publication tests.
