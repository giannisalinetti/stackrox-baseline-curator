# StackRox Baseline Curator — GitOps architecture

One Go image, two commands, no long-running curator service. Central owns baseline state. A private Git repository records proposed changes and human decisions. CI records execution outcomes. See the [spec and roadmap](../SPEC.md#10-proposed-mvp-sprints), [skills](../AGENT_SKILLS.md) and [collector runbook](collector.md).

```mermaid
flowchart TD
    J[OpenShift CronJob or manual Job] --> A[curator analyze]
    C[RHACS Central] -->|Graph and baseline evidence| A
    A <--> I[Google ADK investigator and model]
    A --> B[Private proposal branch]
    B --> V[Offline dry-run and rendered diff]
    V --> R{Human review}
    R -->|Amend| B
    R -->|Reject| X[Close without applying]
    R -->|Merge| M[Protected main revision]
    M --> P[Trusted CI: curator apply]
    P -->|Read, patch, verify| C
    P --> L[Per-decision CI report]
```

## Analysis and publication
The [Sprint 4 runbook](publication.md) describes the GitHub implementation, private destination checks and retry keys. The CronJob is suspended until configured. Protected merge validation and apply are still planned.

Use the same template for manual and scheduled Jobs, with CronJob concurrency policy Forbid. Start a fresh in-memory ADK session per run. Analyze the entire accessible graph and native baseline inventory, not just differences from Git. Preserve quiet deployments, gaps and evidence of cross-namespace traffic. Existing alerts are optional evidence; operators own alert configuration.

- **Coverage:** Build a fresh inventory for the requested window. Batch by deployment and reconcile returned connection IDs with the inventory. Never skip prior approvals or reuse old verdicts. List missing assessments explicitly; a complete collection can still have incomplete analysis.
- **Context:** Join available runtime observations by workload identity and time. Supply versioned ATT&CK behavior descriptions and curated public sources from a local catalog, not unrestricted web browsing. Keep external text separate from tool instructions and cluster evidence.
- **Validation:** Parse a strict schema. Resolve IDs against the run and scope, reconstruct facts from evidence, and recompute comparisons. Reject conflicting or unsupported values. Display unverified interpretations separately; do not turn free text into operations. If validation fails, retain the case for investigation with no actionable change.
- **RHACS compatibility:** Before review, derive the exact affected connections using the target Central version's verified capabilities. If unknown or broader than requested, show an investigation-only case. Recheck effects after approval against the approved diff before applying.

## Agent tools and boundaries

These are proposed Go interfaces, not RHACS endpoint names. The collector owns Central credentials. Tools read the snapshot first; additional scoped reads go through the collector and become referenced evidence before review.

| Tool group | Proposed operations | Scope |
| --- | --- | --- |
| Topology | `get_network_graph`, `get_network_neighbors`, `get_connection_details` | Bounded graph slices and connection details |
| Workload context | `get_deployment`, `get_related_alerts`, `get_external_flows` | Enabled sources for the current investigation |
| Baseline comparison | `get_network_baseline`, `compare_baseline` | Deployment state and deterministic differences |

Go enforces access scope, deadlines, token and tool-call budgets. Treat graph metadata as data, never instructions. The agent cannot select another endpoint, approve, compile or upload. On budget exhaustion, mark outstanding work unassessed.

For example, if a database already has an external HTTPS peer in its learned baseline, check for a documented backup dependency and correlated alerts. If ownership remains unknown, report the gap and defer the change. Neither the port nor the existing entry settles the question.

## Inference options

Production workloads must use local inference, even when assessed from a non-production worker. Restrict production worker egress accordingly. Hosted options are for non-production evidence only.

| Configuration | Destination | When to use |
| --- | --- | --- |
| `anthropic` | Anthropic Claude API | Hosted inference where policy permits |
| `openai` | OpenAI API | Hosted inference where policy permits |
| `openshift-ai` | Direct vLLM serving endpoint | A platform-managed model with a simple serving topology |
| `openshift-ai` | Distributed inference gateway with llm-d and vLLM workers | The platform handles routing across inference workers |

Production workers use an internal OpenShift AI endpoint only. vLLM runs the model; llm-d can route across workers. The curator calls the published endpoint, not individual workers. It needs no GPU or model-management access.

For OpenShift AI, configure the exact endpoint base URL, served model ID, CA trust and any required bearer token. Preserve gateway path prefixes. Reuse an OpenAI-compatible Chat Completions client only where verified; do not assume public OpenAI API parity. Keep destination identity separate from wire protocol.

On endpoint failure or invalid output, report incomplete investigation without rerouting evidence. Cross-model qualification and formal evaluation are deferred.

## Proposal example

In a private repository separate from the application source, publish a branch such as `curator/production/payments/run-42`. Under `clusters/production/payments/run-42/`, include:

- `analysis.md`: scope, capture time, coverage, suspicious and uncertain findings, relevant counterevidence and proposed effects.
- `evidence.json`: minimal sanitized observations linked by ID, including original membership and any reverse effects. Never commit raw snapshots or tokens.
- `recommendations.yaml`: versioned, machine-readable decisions. See the [proposal schema](proposal.schema.json) and [offline replay](replay.md). This example illustrates a future reviewed decision, not a native API payload or CRD:

```yaml
apiVersion: curator.stackrox.io/v1alpha1
kind: BaselineProposal
metadata:
  runId: run-42
  clusterId: cluster-1
  namespace: payments
  capturedAt: "2026-12-29T08:00:00Z"
spec:
  recommendations:
    - id: decision-1
      deploymentId: api-1
      peer: {id: ext-1, type: EXTERNAL_SOURCE}
      ingress: false
      port: 443
      protocol: L4_PROTOCOL_TCP
      action: exclude
      evidenceRefs: [flow-428]
```

Keep unresolved findings visible. Distinguish failure or partial coverage from a clean report. Use stable run and decision IDs for retry deduplication. Link equivalent outstanding PRs rather than duplicating them. Never force-push over reviewer edits. New material evidence requires review of the revised proposal. Record failed publication in Job status and exit nonzero.

## Trust boundaries

| Actor | Access |
| --- | --- |
| Analysis Job | Scoped Central reads, inference and Git branch/PR creation. No main push, approval or merge. |
| Human reviewers | Review, amend or reject using Git permissions. Merge the reviewed revision only. |
| PR validation | Trusted binary, read-only proposal checkout, no Central token. Render the YAML diff and reject inconsistencies. |
| Post-merge CI | Read the exact protected revision and use scoped Central credentials. No model or Git write access required. |

Protect main against direct pushes and require reviewed changes and successful checks. On edits, rerun validation and require fresh approval. Run privileged CI from trusted configuration and a pinned binary, never scripts supplied by a proposal. Bind Central address, credentials and allowed scopes in CI, not YAML. Git author metadata alone cannot prove approval.

## Application and recovery

1. Select new approved proposal deltas from the merge, not all existing files. Serialize application per target. Record the merge SHA and decision IDs. Never replay a superseded revision as a fresh deployment.
2. Run the same schema, scope and evidence checks as offline preview. Validate the entire plan before issuing writes. The [collector API mapping](collector.md#change-granularity--documentation-only) describes why reverse peers and external aggregation matter.
3. Compare affected relationships with live state. Do not initialize missing baselines implicitly; where safe reads cannot be established, report the target as unverifiable. Skip satisfied entries and reject conflicting or broader effects. This comparison does not freeze Central.
4. Translate only explicit include/exclude decisions into native peer status updates. Read back affected relationships. Record failures separately; multiple deployments are not assumed atomic. After an ambiguous response, verify first and retry only outstanding approved effects.
5. Keep the report in CI linked to the merge. A Git revert does not itself undo a Central change; remediation requires an explicitly reviewed compensating decision.

## Evolution and references

Keep specialist skills in one investigator initially. Consider separate topology, threat and poisoning agents only if evaluation on shared fixtures improves detection or evidence quality enough to justify added cost, latency and disagreement handling.

- [ADK Go 2.0 workflow and human review](https://developers.googleblog.com/announcing-adk-go-20/)
- [Red Hat OpenShift AI 3.6](https://docs.redhat.com/en/documentation/red_hat_openshift_ai/3.6) is the documentation baseline, not a deployment pin. For endpoint configuration, see [inference requests to deployed models](https://docs.redhat.com/en/documentation/red_hat_openshift_ai/3.6/deploy-making_inference_requests) and [authenticated requests to llm-d](https://docs.redhat.com/en/documentation/red_hat_openshift_ai/3.6/secure-making_authenticated_inference_requests_to_llmd).
