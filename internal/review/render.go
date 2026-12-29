package review

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Decision struct {
	ID string `json:"id"`
	Target
	Action             string   `json:"action"`
	EvidenceRefs       []string `json:"evidenceRefs"`
	Rationale          string   `json:"rationale,omitempty"`
	SupportingEvidence string   `json:"supportingEvidence,omitempty"`
}
type Spec struct {
	Recommendations []Decision `json:"recommendations"`
}
type Proposal struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
}

// Draft makes no inference or authorization decisions.
func (e Evidence) Draft() Proposal {
	p := Proposal{Version, "BaselineProposal", e.Metadata, Spec{[]Decision{}}}
	for _, f := range e.Flows {
		p.Spec.Recommendations = append(p.Spec.Recommendations, Decision{"decision-" + strings.TrimPrefix(f.ID, "flow-"), f.Target, "defer", []string{f.ID}, "", ""})
	}
	return p
}

// Use JSON-quoted scalars and flow mappings within a YAML block sequence.
func (p Proposal) YAML() ([]byte, error) {
	var b strings.Builder
	metadata, err := json.Marshal(p.Metadata)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "apiVersion: %s\nkind: BaselineProposal\nmetadata: %s\nspec:\n  recommendations:", Version, metadata)
	if len(p.Spec.Recommendations) == 0 {
		b.WriteString(" []")
	}
	b.WriteByte('\n')
	for _, d := range p.Spec.Recommendations {
		data, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "    - %s\n", data)
	}
	return []byte(b.String()), nil
}

var unsafe = regexp.MustCompile("[^a-zA-Z0-9._:/-]")

func Label(s string) string {
	if s == "" {
		return "(unresolved)"
	}
	return "`" + unsafe.ReplaceAllString(s, "?") + "`"
}

func (e Evidence) Markdown() []byte {
	return e.RenderInventory("", "Unassessed connections")
}

func (e Evidence) RenderInventory(summary, heading string) []byte {
	return e.RenderDecisions(summary, heading, e.Draft())
}
func (e Evidence) RenderDecisions(summary, heading string, p Proposal) []byte {
	var b strings.Builder
	ns := e.Metadata.Namespace
	if ns == "" {
		ns = "all namespaces"
	} else {
		ns = Label(ns)
	}
	fmt.Fprintf(&b, "# Network baseline review — %s\n\nCluster %s · %s · since %s · captured %s\n\n",
		e.Metadata.RunID, Label(e.Metadata.ClusterID), ns, e.Since.Format(time.RFC3339Nano), e.Metadata.CapturedAt.Format(time.RFC3339Nano))
	fmt.Fprintf(&b, "Collection complete: **%t** · inventory complete: %t · graph available: %t · collector issues: %d\n\n", e.Complete, e.InventoryComplete, e.GraphAvailable, e.IssueCount)
	if summary != "" {
		b.WriteString(summary)
	} else {
		fmt.Fprintf(&b, "**Uncertain — investigation not run.** %d unassessed deployment-relative connections. All deferred: existing entries remain unchanged and no new peers are added. Check missing reads and confirm workload purpose before deciding. Baseline membership is not proof of legitimacy.\n\n", len(e.Flows))
	}
	b.WriteString("## Coverage\n\n| Namespace | Deployment | Baseline | Observed connections |\n|---|---|---|---|\n")
	counts := map[string]int{}
	for _, f := range e.Flows {
		if f.Observation == "observed" {
			counts[f.DeploymentID]++
		}
	}
	for _, d := range e.Deployments {
		status := "available"
		if !d.BaselineAvailable {
			status = "**missing**"
		}
		count := "unknown"
		if e.GraphAvailable {
			count = fmt.Sprint(counts[d.ID])
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", Label(d.Namespace), Label(d.ID), status, count)
	}
	b.WriteString("\n## " + heading + "\n\nEvidence IDs refer to evidence.json. Reverse IDs link captured counterparts only, not verified write effects.\n\n| Owner | Direction | Peer type / ID | Destination | Graph | Membership | Action | Evidence | Reverse |\n|---|---|---|---|---|---|---|---|---|\n")
	for i, f := range e.Flows {
		direction := "egress"
		if f.Ingress {
			direction = "ingress"
		}
		fmt.Fprintf(&b, "| %s | %s | %s / %s | %s:%d | %s | %s | %s | %s | %s |\n", Label(f.DeploymentID), direction, Label(f.Peer.Type), Label(f.Peer.ID), Label(f.Protocol), f.Port, f.Observation, f.Membership, p.Spec.Recommendations[i].Action, f.ID, f.ReverseID)
	}
	return []byte(b.String())
}
