# Sprint 2 — offline review

Replay one [collector](collector.md) snapshot at a time. This development tool needs Go, not Central, Git credentials or an LLM. It does not publish, approve, run inference or apply changes.

From the repository root:

```bash
work=$(mktemp -d)
go build -buildvcs=false -o "$work/replay" ./cmd/replay
"$work/replay" internal/review/testdata/complete.json "$work/first"
cat "$work/first/analysis.md"
"$work/replay" internal/review/testdata/partial.json "$work/second"
# Expected exit 1 above: missing database baseline. The report is still available.
cat "$work/second/analysis.md"
```

For a real capture, substitute the collector JSON path and a **new** output directory. Replay refuses to overwrite a directory. Keep both input and output private. Malformed graphs and scope mismatches fail before rendering. Inspect the original private snapshot for detailed collector errors.

## What to check

- Both runs have three deployments and five review rows. Two destination ports each produce an API egress and a database ingress row. The quiet deployment's backup peer exists only in its baseline. It is not evidence of traffic during the window.
- On the first run the database explicitly forbids TCP 443; TCP 8443 is absent, not forbidden. On the second run both memberships are unknown. No state carries forward. A missing graph likewise means unknown observation, not inactivity.
- Each directory contains **analysis.md** (coverage and dispositions), **evidence.json** (allowlisted fields, timestamps and pointers into the private capture), and **recommendations.yaml** ([schema](proposal.schema.json)). The evidence retains deployment and peer identifiers and namespaces, not arbitrary labels, raw responses or error messages. A null last-active time means unavailable.
- Flow and decision IDs use cluster, owner, peer type and ID, direction, destination port and protocol. An unresolved ID or zero port makes coverage partial and uses a source pointer to avoid merging unrelated observations. Such IDs are snapshot-local. Run IDs identify the normalized capture, not approval. Reverse IDs link inventory rows only; they do not prove Central's write behavior.
- Every row is unassessed and deferred. Successful replay means complete **collection**, not a clean security assessment. The schema describes structure, not authorization or semantic validation. Sprint 3 adds investigation; Sprint 5 validates reviewed changes offline.
