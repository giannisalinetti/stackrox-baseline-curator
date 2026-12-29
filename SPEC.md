# StackRox Baseline Curator — GitOps specification

Status: [Collector](docs/collector.md) live reads validated on RHACS 5.0.2. [Offline replay](docs/replay.md) demonstrated with synthetic snapshots. [Snapshot investigation](docs/investigation.md) demonstrated with Claude on synthetic data. [GitHub publication](docs/publication.md) is opt-in. [Offline desired-state preview](docs/reconciliation.md) is implemented. Continuous reconciliation is planned, not implemented.

## 1. Purpose and agreed requirements

Help operations and security teams detect potentially malicious traffic, especially flows learned as normal during discovery, and correct native RHACS network baselines after human review. Routine housekeeping of legitimate temporary traffic is not the primary objective.

RHACS discovery resembles trust on first use (TOFU): observation establishes baseline membership, not legitimacy. After discovery, new out-of-baseline flows are anomalous. Marking a learned flow anomalous and enabling baseline violations are distinct. Operators own runtime policy creation and alert configuration. The curator neither checks readiness nor manages policies. Do not promise retroactive alerts, suppression of unrelated runtime policies, or traffic blocking.

Ship one Go binary with two commands. Git owns explicitly managed peer relationships; Central retains ownership of unmanaged peers. Both review and desired-state documents use `baselinecurator.io/v1alpha1`.

- `curator analyze` runs in a scheduled OpenShift CronJob or manual Job, investigates traffic with Google ADK and proposes changes on a branch in a private baseline repository.
- Operations and security teams review the evidence and amend decisions in a pull request (PR) or merge request (MR). Merging the reviewed revision into the configured protected branch (default `main`) authorizes its explicit changes.
- `curator reconcile` runs as an OpenShift Deployment. It polls Git and Central even when the revision is unchanged, corrects managed drift and verifies convergence without inference.

The curator runs on OpenShift with Google ADK. Production assessments use only local Red Hat OpenShift AI inference (vLLM directly or through llm-d), with no public fallback. Claude and OpenAI APIs remain options for non-production data. See the [architecture draft](docs/architecture.md).

## 2. Scope and open decisions

Git hosting supplies the review UI, authentication, permissions and history. No custom web service, application database, PVC or persistent agent session is required. See the [architecture](docs/architecture.md) and [skill contracts](AGENT_SKILLS.md).

Choose the Git host, CI runner, repository and reviewer rules, schedule/timezone, default lookback, permitted evidence and retention, model IDs and supported platform versions at deployment. Keep application source separate from review data. Policy management, traffic enforcement and replaying historical proposals are out of scope.

## 3. Inputs and scope

- Cluster: required; accept a stable ID or uniquely resolvable name. Ambiguous names fail with actionable feedback.
- Namespace: optional; omission means cluster-wide analysis. When supplied, retain ingress and egress edges crossing its boundary, but do not authorize changes to outside deployments.
- Interval: optional absolute start/end timestamps with timezone, or relative duration. Resolve relative intervals once at run start and store UTC bounds.
- Connection configuration: Central endpoint, TLS trust configuration, and a credential reference. Credentials are never model input or report content.
- Operational configuration: provider (`anthropic`, `openai`, or `openshift-ai`), model ID, credential reference, tool-call and token budgets, request deadlines, retry limits, and private Git destination and approved branch prefix. Inject credentials at runtime; never embed them in the container image.
- For OpenShift AI, configure the inference base URL (including any routing prefix), served model ID, TLS trust and endpoint authentication as required. An internal deployment must work without public model API credentials or connectivity.

Reject invalid intervals and unsupported filters. Report requested scope separately from effective scope and available coverage. Do not silently substitute a current graph for unavailable historical data. If the target API cannot represent an exact historical window, explicitly report the limitation and whether analysis can proceed as partial.

## 4. Assessment workflow

- Every run starts with a fresh graph for the entire requested scope and available window. Reassess every connection, including unchanged and previously approved ones. History can inform analysis but cannot exempt any flow. Prioritization changes order only. Report incomplete coverage if data or budget runs out; never carry forward a verdict as a fresh assessment.
- Collection produces a versioned evidence snapshot, including completeness and errors.

Use one investigator with typed read tools and bounded retries. Resolve relative windows once. The graph API checked in Sprint 1 has a lower bound only; reject unsupported historical end times. Record deployment and graph coverage independently. A missing baseline makes the affected target investigation-only. Some Central GETs can initialize missing state; see the [collector caveat](docs/collector.md). The model cannot opt in.

## 5. Evidence and assessment

### Evidence records

Each record has a stable reference, source/API operation, scope/entity identifiers, collection time, observation time or interval when available, and provenance back to the captured response. Mark unavailable fields explicitly. Keep raw evidence out of Git and model prompts by default. Retain sanitized supporting excerpts sufficient for review.

Distinguish observed network communication from connectivity allowed by policy. Preserve entity types and unresolved endpoints; do not convert aggregate Internet nodes into invented IP addresses or domains.

### Analysis signals

Candidate signals include unexpected external peers, unusual ports, cross-namespace communication inconsistent with intended application boundaries, and differences from existing baselines. Correlate with workload purpose and related alerts only where permitted evidence exists.

Temporal claims such as beaconing, sudden spikes, or first-seen connections require suitable observations and comparison coverage. Do not infer payload contents, traffic volumes, or malicious intent from graph topology alone. A vulnerability on a workload is context, not proof that a particular connection is malicious.

Frequent or long-lived traffic is not automatically trusted: the observation period itself may contain compromised behavior. Absence of alerts is not evidence that a flow is safe.

### Evidence and model guardrails

Correlate graph observations with permitted workload metadata, process activity and existing RHACS alerts when available. Use a versioned local [MITRE ATT&CK dataset](https://attack.mitre.org/resources/attack-data-and-tools/) and optionally curated public advisories as reference material. Record source, version or retrieval date and identifier. A matching behavior suggests a hypothesis, not proof of activity. Do not send cluster identifiers to public searches.

Go owns observed facts and computes baseline membership. Separate those facts from model hypotheses and explanatory text. Require structured findings with valid scoped evidence references. A real reference alone does not establish that it supports a claim. Unsupported conclusions remain visible as unresolved and cannot drive a change. Never use model confidence alone as authorization.

### Finding contract

| Field | Meaning |
| --- | --- |
| finding_id / connection_id | Stable references within a run |
| connection | Source, destination, entity types, owning deployment, direction, port, protocol |
| assessment | expected, suspicious, or insufficient_evidence (display as **Uncertain**) |
| severity | informational, low, medium, high, or critical; potential impact, not likelihood |
| confidence | low, medium, or high with a justification; not a calibrated probability |
| hypothesis / reference_refs | Inferred behavior and external references, distinct from observed facts |
| evidence_refs | Supporting observations, including contradictory evidence |
| explanation | Concise evidence-based justification, not hidden model reasoning |
| recommendation | include, exclude, or defer |
| impact | Consequences of the baseline change and likely false-positive concerns |
| gaps | Missing evidence and suggested follow-up |

The report also lists analysis coverage, unassessed connections, tool failures, and budget exhaustion. Every connection in the declared review scope must have an explicit disposition or be identified as unassessed.

## 6. Git review and approval

Publish a Markdown report, versioned YAML proposal and sanitized evidence on a review branch. Show snapshot time, scope, coverage, model, evidence, uncertainty, rationale and exact before/after effects, including reverse peers. Only reviewed `NetworkBaseline` manifests matching the [schema](docs/networkbaseline.schema.json) define desired state; prose and comments cannot authorize a change. See the [proposal example](docs/architecture.md#proposal-example).

- Show additions, removals, retained entries, and unresolved items relative to the captured baseline state.
- Rejecting an agent recommendation does not imply the opposite action: the operator must choose the final disposition.
- Deferred existing entries remain unchanged; deferred new connections are not added. Report both explicitly.
- Missing or contradictory support for a decision, low confidence or explicit model uncertainty requires a visible **Uncertain** label and `defer`. Show the gap, plausible benign explanation and suggested follow-up. Never preselect these flows for changes or include them in bulk approval. An operator must resolve each individually with a documented rationale and supporting evidence before approving a revised change. Preserve the original finding.

Require a human review of the final revision and passing validation before merge. Revalidate edits and refresh the rendered diff; invalidate stale reviews. The analysis identity cannot approve, merge, bypass protection or push to main. Closing without merge has no Central effect. Link the merge revision, review record and CI result. Never interpret a YAML approval flag or a branch name alone as proof of approval.

## 7. Selective reconciliation

- Keep advisory `BaselineProposal` reports under `reports/`. Propose corresponding `NetworkBaseline` edits under `clusters/` in the same PR. Never interpret historical reports as instructions.
- Pre-merge `curator reconcile --once --dry-run` validates the checkout against captured evidence offline. Preview the managed diff including ownership changes without Central access or privileged secrets.
- Each cycle pin the latest reviewed protected revision, validate the entire managed scope and compare it with live Central. Skip writes on unavailable, invalid or conflicting inputs. Serialize cycles per target. Support `--once` for one cycle.
- Map reviewed `exclude` to `untrusted` (ANOMALOUS) and `include` to `trusted` (BASELINE). Deferred or preserved proposals do not edit desired state. Removing a declaration releases ownership without changing Central. Never replace whole baselines, change locks or alter policies.
- Validate scope, deployment and peer identities, direction, protocol, destination port and all indirect effects against the target version. Reject unrepresentable or out-of-scope effects rather than broadening the change.
- Read current state for idempotency, skip satisfied decisions, apply targeted peer updates and verify both sides where relevant. Mere absence from the baseline does not prove explicit exclusion. Fail closed on ambiguous identities or unknown affected state. No freeze or whole-baseline equality requirement; unrelated drift is accepted.
- Record applied, unchanged, failed and unverified outcomes per decision with the merge revision. Exit nonzero on incomplete one-shot execution; report failures and retry on subsequent controller cycles. Reconcile uncertain outcomes before retrying; never blindly replay an entire merge. A merge alone is not proof of remediation.

## 8. Operational boundaries

Use a non-root OpenShift-compatible image supporting arbitrary UIDs, injected Secrets, ConfigMaps, TLS verification, proxy and custom CA support. Keep Central read credentials, inference credentials and branch-scoped Git access in the analysis Job. Inject scoped Central write credentials only into the trusted reconciler with read-only Git access. Never run PR-controlled code with write credentials. Treat model output, Git data and workload metadata as untrusted input. Do not commit credentials, raw graphs or sensitive logs.

## 9. Acceptance criteria

1. Cluster and namespace runs preserve boundary peers without widening target scope. Unsupported windows and incomplete reads cannot appear clean.
2. Every run reassesses unchanged and previously approved connections, including baseline-only peers. Missing partitions are visible.
3. Reject fabricated evidence and mismatched claims. Uncertain flows default to defer; unresolved entries cannot be applied even if merged.
4. Production inference stays local, including during outages. Only read tools are available to ADK.
5. Scheduled and manual runs publish equivalent private review artifacts. Retries avoid duplicate PRs and never overwrite reviewer edits.
6. Evidence and YAML edits require renewed validation and review. Closed, unmerged or superseded revisions cannot trigger live writes.
7. Dry-run makes no Central calls. Untrusted jobs cannot obtain write credentials. Only protected desired state is eligible; deleting a declaration causes no PATCH.
8. Tests cover two ports on one peer, reverse effects, namespace boundaries, forbidden peers and unsupported targets. No unrelated entry or lock changes.
9. Repeating an already satisfied decision performs no PATCH. Partial failures produce nonzero status and a per-item report. Ambiguous writes are reconciled before retry.
10. Pilot runs demonstrate a suspicious learned flow, a deferred flow, human amendments, merge, verified result and traceability from finding to reconciliation outcome. Introduce managed drift without a new commit and demonstrate repair while unmanaged peers remain unchanged.

Formal model evaluation, broad model certification and dedicated adversarial testing remain deferred.

## 10. Proposed MVP sprints

Six two-week planning increments, not delivery commitments. Each sprint ends with a repeatable demonstration. No live changes during analysis or PR validation.

| Sprint | Deliverable | Exit demonstration |
| --- | --- | --- |
| 1 — Central contract (live demo passed) | Retain Go collector, TLS tests and synthetic fixtures. Confirm installed version, access, filters, retention, initialization and peer semantics. | Compare live scoped reads with known inventory; document gaps. Verified on RHACS 5.0.2; [coverage limits](docs/collector.md#live-validation--rhacs-502) recorded (AC 1). |
| 2 — Evidence and proposal (offline demo passed) | Normalize inventory, stable IDs and membership. Define YAML schema, sanitized evidence and Markdown renderer. | Replay two snapshots, including a quiet deployment and missing partition (AC 2). |
| 3 — ADK investigation (demo passed) | Integrate a single investigator, scoped tools, local ATT&CK references, provider adapters and Go validation. | Detect a suspicious learned flow, defer uncertainty and handle inference failure (AC 3–4). |
| 4 — Git publication (local tests and server dry-run passed) | Package analyze for manual Jobs and CronJobs. Publish branches and PRs with deduplication and separate credentials. | Retry a scheduled and manual run without losing human edits (AC 5). |
| 5 — Desired state and protected review (local tests; live branch controls pending) | Define the NetworkBaseline schema, publish proposed manifest edits, support a configurable protected branch and validate evidence and desired state offline. | Demonstrate edits, rejection, stale review invalidation and offline preview without privileged secrets (AC 6–7). |
| 6 — Reconciliation and pilot | Deploy the polling reconciler with scoped drift correction, verification, retry handling and per-cycle reporting. | Exercise failure cases against fixtures, then pilot on an authorized test Central with verified contracts (AC 8–10). |

## 11. References and implementation prerequisites

See [RHACS 4.11 Operating, §§6.3–6.3.4](https://docs.redhat.com/en/documentation/red_hat_advanced_cluster_security_for_kubernetes/4.11/pdf/operating/Red_Hat_Advanced_Cluster_Security_for_Kubernetes-4.11-Operating-en-US.pdf#page=137) for discovery, anomaly marking and alerting behavior. Verify API mappings separately.

Use [Red Hat OpenShift AI 3.6 documentation](https://docs.redhat.com/en/documentation/red_hat_openshift_ai/3.6) as the reference for vLLM model serving, distributed inference with llm-d, endpoint configuration and authentication. Verify compatibility against the deployed endpoint.

- [Google ADK Go](https://github.com/google/adk-go): selected framework; verify the pinned release's actual Go APIs rather than assuming Python feature parity.
- [RHACS 4.11 API object reference](https://docs.redhat.com/en/documentation/red_hat_advanced_cluster_security_for_kubernetes/4.11/html/api_reference/common-object-reference): describes deployment-scoped network baselines and peer representations. This is a reference, not a declaration that 4.11 is the target version.

Before live reconciliation implementation, inspect the target Central API documentation and verify graph filtering/time semantics, retention, read permissions, baseline update semantics, and supported peer operations. Do not invent endpoint paths or promise an import format before this verification.

Model compatibility testing is future work. Keep provider-specific behavior inside the adapter.
