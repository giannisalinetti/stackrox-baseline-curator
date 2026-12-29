# Sprint 1 — Central collection

This runbook covers the existing standalone prototype. The [GitOps roadmap](../SPEC.md#10-proposed-mvp-sprints) reuses collection in `curator analyze`. Only the planned post-merge `curator apply` path may submit peer changes. Offline dry-run uses captured proposal evidence and never calls Central.
Use [offline replay](replay.md) to render a saved snapshot without another Central request. The collector reports `inventoryComplete` independently of graph and baseline reads.

The collector makes GET requests only. It writes one JSON snapshot to stdout, not a finding, approval or upload file. It uses Go 1.26 and the standard library. No model or Kubernetes access is needed.

## Offline demonstration

From the repository root:

```sh
go test -v ./...
go build -buildvcs=false -o /tmp/stackrox-collector ./cmd/collector
/tmp/stackrox-collector -help
```

The tests run a local TLS server using [synthetic fixtures](../internal/central/testdata). No real deployment identifiers or live traffic were captured. Cluster scope has three deployments. The shop scope has two (including a quiet deployment); data has one. Both retain the shop → data relationship on TCP 443 and 8443, but only fetch baselines for their own targets. The tests also exercise denied reads, bad edges, mismatched baselines and redirects.

## Live comparison

Set ROX_CENTRAL_ADDRESS to the Central HTTPS host with optional port, and inject ROX_READ_TOKEN through the environment. Use a scoped read token, not an administrative token. Add -ca with a PEM bundle for private trust roots. Store reports privately; they contain topology and baseline data.

```sh
umask 077
since=$(date -u -d '24 hours ago' +%Y-%m-%dT%H:%M:%SZ)
/tmp/stackrox-collector -cluster "$CLUSTER_ID" -since "$since" > cluster.json
/tmp/stackrox-collector -cluster "$CLUSTER_ID" -namespace shop -since "$since" > shop.json
```

Replace shop with a known namespace. These commands intentionally **exit 1 with partial JSON** because baseline reads are disabled by default. Inspect issues before using the data. A fatal configuration, metadata or cluster resolution error produces no report. A successful full collection exits 0. The CLI lookback defaults to 24h for demonstration, not a scheduling decision. Use either -lookback or -since. Historical end bounds (-until) are rejected before contacting Central.

**GET side effect:** In [StackRox 4.11.0's baseline handler](https://github.com/stackrox/stackrox/blob/4.11.0/central/networkbaseline/service/service_impl.go), GetNetworkBaseline can call createBaseline when none exists. The status lookups have similar behavior. Only add `-allow-baseline-initialization` when this server-side behavior is acceptable. The flag enables GETs only; no PATCH, lock, unlock or policy operation is implemented. For strict no-change operation leave it off and treat baseline membership as unknown.

## Contract checked against upstream 4.11.0

Paths are relative to /v1. Permissions are source-level read requirements, not verified grants on an installed Central. Access scopes may silently limit results.

| GET | Source and read access | Collector behavior |
| --- | --- | --- |
| metadata | [Metadata](https://github.com/stackrox/stackrox/blob/4.11.0/central/metadata/service/service_impl.go), authenticated identity | Record version; fail if unavailable. |
| clusters | [Cluster](https://github.com/stackrox/stackrox/blob/4.11.0/central/cluster/service/service_impl.go), Cluster | Require one exact name or ID match. |
| deployments | [Deployment](https://github.com/stackrox/stackrox/blob/4.11.0/central/deployment/service/service_impl.go), Deployment | Cluster ID and optional Namespace query, pagination.limit and pagination.offset; validate returned scope and reject duplicate IDs. |
| networkgraph/cluster/{clusterId} | [Graph](https://github.com/stackrox/stackrox/blob/4.11.0/central/networkgraph/service/service_impl.go), NetworkGraph and deployment visibility | UTC since, includePorts=true and optional query=Namespace:shop. No end or paging field on [NetworkGraphRequest](https://github.com/stackrox/stackrox/blob/4.11.0/proto/api/v1/network_graph_service.proto). Preserve [outEdges destination indexes](https://github.com/stackrox/stackrox/blob/4.11.0/central/networkgraph/service/builder.go) and all port properties. |
| networkbaseline/{id} | [Baseline](https://github.com/stackrox/stackrox/blob/4.11.0/central/networkbaseline/service/service_impl.go), DeploymentExtension | One opt-in read per inventoried deployment, including quiet ones. Check deployment, cluster and namespace; preserve peers, forbiddenPeers and observation/lock metadata. |

Requests have a 45-second timeout, 128 MiB response limit and ten-minute overall deadline. Redirects are rejected. Partial failures are recorded, not silently retried as empty data. Complete means requested reads and structural checks succeeded, not proof of retention, exhaustive visibility or an atomic snapshot.

## Change granularity — documentation only

The [peer status API](https://github.com/stackrox/stackrox/blob/4.11.0/proto/api/v1/network_baseline_service.proto) defines PATCH /v1/networkbaseline/{deployment_id}/peers with peer entity, destination port, protocol, ingress relative to the owning deployment and BASELINE or ANOMALOUS status. This is not a full graph upload. The [manager](https://github.com/stackrox/stackrox/blob/4.11.0/central/networkbaseline/manager/manager_impl.go) can mirror the change into the other deployment's baseline, maintain forbidden peers and aggregate discovered external peers. The planned apply command must account for both endpoints and reject effects outside approved scope, even when only one deployment appears in the path.

## Still to verify on the target installation

Record Central version and token scope, confirm query matching and pagination against a known inventory, compare both directions of boundary traffic and check actual retention against requested time. Verify native responses on pre-existing test baselines where initialization is acceptable. Compare fixture shapes with sanitized captures before asserting compatibility. No live Central check or write was performed for this draft.
