# Sprint 5 — Review and offline reconciliation

The analyzer proposes changes. People decide in a private Git repository.
The offline preview reads local files only. It never authenticates to Central,
calls a model, fetches Git, merges a PR or writes desired state. A successful
preview means the documents agree, **not** that approval or remediation occurred.
Live convergence is Sprint 6.

## Try it without credentials

From the source repository:

```sh
work=$(mktemp -d)
go build -o "$work/curator" ./cmd/curator
go run ./cmd/replay internal/review/testdata/complete.json "$work/example"
"$work/curator" reconcile --once --dry-run --root "$work/example"
go test -count=1 -v ./internal/desired ./cmd/curator ./internal/publish
```

Replay makes no findings: expect zero managed peers and one report. The CLI
integration test uses synthetic Central and model responses to exercise a paired
TCP 443 exclusion while leaving TCP 8443 and a quiet deployment unmanaged.
The local analyzer output directory also works as `--root`; its manifests are
proposed edits only. Publication merges those edits with the pinned Git base.

## What to review

- `reports/<cluster-id>/<namespace-or-_all>/<run-id>/` contains the original
  analysis, evidence and [BaselineProposal](proposal.schema.json). Preserve
  previously merged evidence and decisions. Submit corrections as a new review.
- `clusters/<cluster-id>/<namespace>/<deployment-id>.yaml` contains a
  [NetworkBaseline](networkbaseline.schema.json) with explicit managed peers.
  Deployment IDs, not display names, identify targets. Before enabling the check,
  archive any legacy report directories outside these trees. Do not relabel old
  evidence: the version is part of the run digest.
- The planner suggests **untrusted** only for a complete investigation and
  capture with observed, reciprocal deployment rows, learned on one side and
  explicitly forbidden on the other, both independently assessed as suspicious
  with corroborating evidence. This proposes ownership of both sides, not two
  blind writes. It never automatically suggests trust.
- Only TCP/UDP deployment pairs with exact ports, both baselines and both
  endpoints in scope are supported. External, unresolved, unobserved and
  out-of-scope targets stay investigation-only. Captured state is not a guarantee
  of the live API's effects.

For an amendment, keep proposal IDs, row order, targets and evidence references
intact. Edit both reciprocal actions and the corresponding manifest entries in
the same PR. Use `exclude` → `untrusted` or `include` → `trusted`. Each declaration
must reference its own decision ID and the same run ID as its reverse.
For any inclusion or a non-suggested exclusion, add nonempty `rationale` and
`supportingEvidence` strings to **each** affected decision, for example a
verified dependency explanation and a change ticket reference. Reviewers must
check these references; the validator cannot verify business intent or authorship.

To reject one suggestion, defer both rows and restore their manifests to the
base revision, preserving other peer edits. To stop managing a previously
approved pair, remove both declarations (delete empty manifests) and retain
the historical report. This releases ownership without inverting trust.
Closing a PR without merging changes nothing.

## Required protected review

Install [the preview workflow](../deploy/github/preview.yaml.example) as
`.github/workflows/preview.yaml` in the **private review repository**. Set
`CURATOR_IMAGE` as a repository variable to a trusted, runner-readable image
pinned by digest. The template assumes no registry login is needed. Match
the workflow branch filter to `-branch` / `REVIEW_BRANCH` (default `main`).
Keep workflow changes under separate trusted review, e.g. required code owners.
Do not give PR jobs Central, inference or Git write credentials.

Require the **Curator offline preview** check, current base, and at least one
independent human approval. Dismiss stale approvals on new commits, require
approval of the latest push, and block direct pushes, force pushes and bypass
for the publisher. The publisher checks the protected flag, not these individual
rules. The validator cannot enforce Git host permissions.

The workflow checks the exact base and PR head against the proposed merge's
parents and runs the following equivalent command on read-only checkouts:

```sh
curator reconcile --once --dry-run --base ./protected --root ./candidate
```

Compare MANAGE, UPDATE, KEEP and RELEASE lines with the PR diff. Without
`--base`, the preview has no prior ownership information and cannot detect
releases. The check rejects missing counterparts, unsupported or duplicate
peers, mismatched evidence and newly proposed actions without declarations.
The run digest detects inconsistent capture data, not a forged report or author.
Each input file is limited to 32 MiB. Keep check logs private.

**Live acceptance test:** on a disposable private review repository, open a
synthetic PR, verify a one-sided edit fails, restore both sides, approve, push
another amendment and confirm the old approval no longer permits merging.
Close without merging and verify the protected branch is unchanged. Repeat
with a reviewed merge and verify the resulting Git tree. No RHACS changes
are expected in Sprint 5.
