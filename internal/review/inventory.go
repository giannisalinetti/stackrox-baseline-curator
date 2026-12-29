// Package review builds a fresh, deployment-relative inventory from one capture.
package review

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/central"
)

const Version = "baselinecurator.io/v1alpha1"

type Metadata struct {
	RunID      string    `json:"runId"`
	ClusterID  string    `json:"clusterId"`
	Namespace  string    `json:"namespace,omitempty"`
	CapturedAt time.Time `json:"capturedAt"`
}
type Peer struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}
type Target struct {
	DeploymentID string `json:"deploymentId"`
	Peer         Peer   `json:"peer"`
	Ingress      bool   `json:"ingress"`
	Port         uint16 `json:"port"`
	Protocol     string `json:"protocol"`
}
type Flow struct {
	Target
	ID          string     `json:"id"`
	Membership  string     `json:"membership"`
	Observation string     `json:"observation"`
	LastActive  *time.Time `json:"lastActiveTimestamp"`
	Sources     []string   `json:"sources"`
	ReverseID   string     `json:"reverseId,omitempty"`
}
type Partition struct {
	ID                string `json:"deploymentId"`
	Namespace         string `json:"namespace"`
	BaselineAvailable bool   `json:"baselineAvailable"`
}
type Evidence struct {
	APIVersion        string      `json:"apiVersion"`
	Metadata          Metadata    `json:"metadata"`
	Since             time.Time   `json:"since"`
	Started           time.Time   `json:"started"`
	CentralVersion    string      `json:"centralVersion"`
	Complete          bool        `json:"complete"`
	InventoryComplete bool        `json:"inventoryComplete"`
	GraphAvailable    bool        `json:"graphAvailable"`
	IssueCount        int         `json:"collectorIssueCount"`
	Deployments       []Partition `json:"deployments"`
	Flows             []*Flow     `json:"flows"`
}

// Only decode fields needed for comparison. Never copy arbitrary metadata or errors.
type property struct {
	Ingress             bool
	Port                uint16
	Protocol            string
	LastActiveTimestamp *time.Time
}
type edge struct{ Properties []property }
type node struct {
	Entity struct {
		Peer
		Deployment struct{ Namespace string }
	}
	OutEdges map[int]*edge
}
type entry struct {
	Entity     struct{ Info Peer }
	Properties []property
}
type baseline struct {
	DeploymentID, ClusterID, Namespace string
	Peers, ForbiddenPeers              []entry
}

func digest(parts ...any) string {
	data, err := json.Marshal(parts)
	if err != nil {
		panic(err)
	} // internal scalar and struct keys only
	return fmt.Sprintf("%x", sha256.Sum256(data))[:32]
}

func Build(r central.Report) (Evidence, error) {
	if r.Cluster.ID == "" || r.Since.IsZero() || !r.Since.Before(r.Started) || r.Finished.Before(r.Started) || r.Deployments == nil {
		return Evidence{}, errors.New("invalid capture scope, interval or inventory")
	}
	e := Evidence{APIVersion: Version, Metadata: Metadata{ClusterID: r.Cluster.ID, Namespace: r.Namespace, CapturedAt: r.Finished.UTC()},
		Since: r.Since.UTC(), Started: r.Started.UTC(), CentralVersion: r.Version, IssueCount: len(r.Issues),
		InventoryComplete: r.InventoryComplete || r.Complete, Complete: r.Complete && len(r.Issues) == 0,
		Deployments: []Partition{}, Flows: []*Flow{}}
	var graph struct{ Nodes []node }
	if len(r.Graph) > 0 && string(r.Graph) != "null" {
		if json.Unmarshal(r.Graph, &graph) != nil || graph.Nodes == nil {
			return Evidence{}, errors.New("invalid graph")
		}
		e.GraphAvailable = true
	} else {
		e.Complete = false
	}

	owners := map[string]bool{}
	type key struct {
		Target
		Source string
	}
	flows := map[key]*Flow{}
	get := func(t Target, source string) *Flow {
		k := key{Target: t}
		// An unresolved peer cannot be joined to another anonymous observation.
		if t.Peer.ID == "" || t.Port == 0 {
			k.Source = source
		}
		if f := flows[k]; f != nil {
			f.Sources = append(f.Sources, source)
			return f
		}
		f := &Flow{Target: t, ID: "flow-" + digest(r.Cluster.ID, k), Membership: "unknown", Observation: "unknown", Sources: []string{source}}
		if owners[t.DeploymentID] {
			f.Membership = "absent"
		}
		if e.GraphAvailable {
			f.Observation = "not observed"
		}
		flows[k] = f
		return f
	}
	namespaces := map[string]string{}
	for _, d := range r.Deployments {
		_, duplicate := owners[d.ID]
		raw, ok := r.Baselines[d.ID]
		if duplicate || d.ID == "" || d.ClusterID != r.Cluster.ID || d.Namespace == "" || r.Namespace != "" && d.Namespace != r.Namespace {
			return Evidence{}, errors.New("invalid deployment scope or duplicate ID")
		}
		owners[d.ID] = ok
		namespaces[d.ID] = d.Namespace
		e.Deployments = append(e.Deployments, Partition{d.ID, d.Namespace, ok})
		if !ok {
			e.Complete = false
			continue
		}
		var b baseline
		if json.Unmarshal(raw, &b) != nil || b.DeploymentID != d.ID || b.ClusterID != d.ClusterID || b.Namespace != d.Namespace {
			return Evidence{}, errors.New("invalid baseline scope")
		}
		for field, entries := range map[string][]entry{"peers": b.Peers, "forbiddenPeers": b.ForbiddenPeers} {
			state := "baseline"
			if field == "forbiddenPeers" {
				state = "forbidden"
			}
			for i, p := range entries {
				if p.Entity.Info.Type == "" || len(p.Properties) == 0 {
					return Evidence{}, errors.New("invalid baseline peer")
				}
				for j, v := range p.Properties {
					if v.Protocol == "" {
						return Evidence{}, errors.New("missing baseline protocol")
					}
					source := fmt.Sprintf("baseline:%s#/%s/%d/properties/%d", d.ID, field, i, j)
					f := get(Target{d.ID, p.Entity.Info, v.Ingress, v.Port, v.Protocol}, source)
					if f.Membership != "absent" && f.Membership != state {
						f.Membership = "conflict"
						e.Complete = false
					} else {
						f.Membership = state
					}
				}
			}
		}
	}
	for i, n := range graph.Nodes {
		if n.Entity.Type == "" {
			return Evidence{}, errors.New("missing graph entity type")
		}
		if n.Entity.Type == "DEPLOYMENT" {
			ns, ok := namespaces[n.Entity.ID]
			actual := n.Entity.Deployment.Namespace
			if n.Entity.ID == "" || ok && actual != "" && actual != ns {
				return Evidence{}, errors.New("invalid graph deployment identity")
			}
			if !ok && (r.Namespace == "" || actual == "" || actual == r.Namespace) {
				e.InventoryComplete, e.Complete = false, false
			}
		}
		for j, link := range n.OutEdges {
			if j < 0 || j >= len(graph.Nodes) || link == nil || len(link.Properties) == 0 {
				return Evidence{}, errors.New("invalid graph edge")
			}
			dst := graph.Nodes[j].Entity.Peer
			for k, p := range link.Properties {
				if p.Protocol == "" {
					return Evidence{}, errors.New("missing graph protocol")
				}
				matched := false
				for _, ingress := range []bool{false, true} {
					owner, peer := n.Entity.Peer, dst
					if ingress {
						owner, peer = peer, owner
					}
					if _, ok := owners[owner.ID]; !ok || owner.Type != "DEPLOYMENT" {
						continue
					}
					matched = true
					source := fmt.Sprintf("graph#/nodes/%d/outEdges/%d/properties/%d", i, j, k)
					f := get(Target{owner.ID, peer, ingress, p.Port, p.Protocol}, source)
					f.Observation = "observed"
					if p.LastActiveTimestamp != nil && (f.LastActive == nil || p.LastActiveTimestamp.After(*f.LastActive)) {
						f.LastActive = p.LastActiveTimestamp
					}
				}
				if !matched {
					return Evidence{}, errors.New("graph edge without inventoried owner")
				}
			}
		}
	}
	for t, f := range flows {
		if t.Peer.ID == "" || t.Port == 0 {
			e.Complete = false
			f.Membership = "unknown"
		}
		if t.Peer.Type == "DEPLOYMENT" {
			reverse := Target{t.Peer.ID, Peer{t.DeploymentID, "DEPLOYMENT"}, !t.Ingress, t.Port, t.Protocol}
			if other := flows[key{Target: reverse}]; other != nil {
				f.ReverseID = other.ID
			}
		}
		slices.Sort(f.Sources)
		e.Flows = append(e.Flows, f)
	}
	slices.SortFunc(e.Deployments, func(a, b Partition) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(e.Flows, func(a, b *Flow) int { return strings.Compare(a.ID, b.ID) })
	e.Metadata.RunID = "run-" + digest(e)
	return e, nil
}

// ValidRunID checks snapshot consistency, not authorship or approval.
func (e Evidence) ValidRunID() bool {
	id := e.Metadata.RunID
	e.Metadata.RunID = ""
	return id == "run-"+digest(e)
}
