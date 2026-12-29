package desired

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/investigate"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

type Capture struct {
	review.Evidence
	Investigation *investigate.Report `json:"investigation,omitempty"`
}

func (c Capture) indexes() (map[string]int, map[string]string, error) {
	e := c.Evidence
	if e.APIVersion != review.Version || !e.ValidRunID() || !safe(e.Metadata.ClusterID) || (e.Metadata.Namespace != "" && !safe(e.Metadata.Namespace)) {
		return nil, nil, errors.New("invalid evidence version, scope or run digest")
	}
	ids := map[string]int{}
	ns := map[string]string{}
	for _, d := range e.Deployments {
		if _, ok := ns[d.ID]; ok {
			return nil, nil, errors.New("duplicate deployment")
		}
		if d.BaselineAvailable {
			ns[d.ID] = d.Namespace
		} else {
			ns[d.ID] = ""
		}
	}
	r := c.Investigation
	if r != nil && len(r.Findings) != len(e.Flows) {
		return nil, nil, errors.New("finding coverage mismatch")
	}
	for i, f := range e.Flows {
		if f == nil || !safe(f.ID) {
			return nil, nil, errors.New("invalid flow")
		}
		if _, ok := ids[f.ID]; ok || r != nil && r.Findings[i].Connection != f.ID {
			return nil, nil, errors.New("duplicate flow or mismatched finding")
		}
		ids[f.ID] = i
	}
	return ids, ns, nil
}

func reverse(t review.Target) review.Target {
	return review.Target{DeploymentID: t.Peer.ID, Peer: review.Peer{Type: "DEPLOYMENT", ID: t.DeploymentID}, Ingress: !t.Ingress, Port: t.Port, Protocol: t.Protocol}
}

func (c Capture) eligible(i, j int, ns map[string]string) bool {
	f, r := c.Flows[i], c.Flows[j]
	return c.Complete && c.InventoryComplete && c.GraphAvailable && c.IssueCount == 0 &&
		supported(f.Target) && r.Target == reverse(f.Target) && r.ReverseID == f.ID &&
		f.Observation == "observed" && r.Observation == "observed" &&
		safe(ns[f.DeploymentID], ns[r.DeploymentID]) &&
		(c.Metadata.Namespace == "" || ns[f.DeploymentID] == c.Metadata.Namespace && ns[r.DeploymentID] == c.Metadata.Namespace) &&
		(f.Membership == "baseline" || f.Membership == "forbidden" || f.Membership == "absent") &&
		(r.Membership == "baseline" || r.Membership == "forbidden" || r.Membership == "absent")
}
func (c Capture) candidate(i, j int) bool {
	r := c.Investigation
	if r == nil || !r.Complete {
		return false
	}
	for _, k := range []int{i, j} {
		f := r.Findings[k]
		if f.Assessment != "suspicious" || f.Confidence != "medium" || f.Failure != "" || !slices.Contains(f.Evidence, c.Flows[k].ID) {
			return false
		}
	}
	a, b := c.Flows[i], c.Flows[j]
	if a.Membership == "forbidden" {
		a, b = b, a
		i = j
	}
	return a.Membership == "baseline" && b.Membership == "forbidden" && slices.Contains(r.Findings[i].Evidence, b.ID)
}

// Draft never infers trust. Only a corroborated, observed mismatch can
// suggest an exclusion. The proposal still requires protected human review.
func (c Capture) Draft() (review.Proposal, error) {
	ids, ns, err := c.indexes()
	if err != nil {
		return review.Proposal{}, err
	}
	p := c.Evidence.Draft()
	for i, f := range c.Flows {
		if j, ok := ids[f.ReverseID]; ok && c.eligible(i, j, ns) && c.candidate(i, j) {
			p.Spec.Recommendations[i].Action = "exclude"
		}
	}
	return p, nil
}

func (c Capture) Plan(p review.Proposal) (map[string]Manifest, error) {
	ids, ns, err := c.indexes()
	if err != nil {
		return nil, err
	}
	expected := c.Evidence.Draft()
	if p.APIVersion != review.Version || p.Kind != expected.Kind || p.Metadata != c.Metadata || p.Spec.Recommendations == nil || len(p.Spec.Recommendations) != len(c.Flows) {
		return nil, errors.New("proposal scope, version or coverage mismatch")
	}
	out := map[string]Manifest{}
	for i, d := range p.Spec.Recommendations {
		want := expected.Spec.Recommendations[i]
		if d.ID != want.ID || d.Target != want.Target || !slices.Equal(d.EvidenceRefs, want.EvidenceRefs) {
			return nil, fmt.Errorf("decision %d does not match captured flow", i)
		}
		if d.Action == "defer" || d.Action == "preserve" {
			continue
		}
		state := map[string]string{"include": "trusted", "exclude": "untrusted"}[d.Action]
		j, ok := ids[c.Flows[i].ReverseID]
		if state == "" || !ok || !c.eligible(i, j, ns) || p.Spec.Recommendations[j].Action != d.Action {
			return nil, fmt.Errorf("%s: unsupported, incomplete or inconsistent reverse action", d.ID)
		}
		if d.Action != "exclude" || !c.candidate(i, j) {
			if strings.TrimSpace(d.Rationale) == "" || strings.TrimSpace(d.SupportingEvidence) == "" {
				return nil, fmt.Errorf("%s: human rationale and supporting evidence required", d.ID)
			}
		}
		m := Manifest{review.Version, "NetworkBaseline", Metadata{d.DeploymentID, ns[d.DeploymentID]}, Spec{c.Metadata.ClusterID, d.DeploymentID, nil}}
		path := m.Path()
		m.Spec.Peers = append(out[path].Spec.Peers, Peer{d.Peer, d.Ingress, d.Port, d.Protocol, state, c.Metadata.RunID, d.ID})
		out[path] = m
	}
	for path, m := range out {
		if err := m.Validate(path); err != nil {
			return nil, err
		}
	}
	return out, nil
}
