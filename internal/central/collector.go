// Package central collects evidence using fixed Central GET endpoints.
package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

type Options struct {
	Cluster, Namespace string
	Since              time.Time
	Baselines          bool
}
type Cluster struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type Deployment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ClusterID string `json:"clusterId"`
	Namespace string `json:"namespace"`
}
type Report struct {
	Version           string                     `json:"centralVersion"`
	Requested         string                     `json:"requestedCluster"`
	Cluster           Cluster                    `json:"cluster"`
	Namespace         string                     `json:"namespace,omitempty"`
	Since             time.Time                  `json:"since"`
	Started           time.Time                  `json:"started"`
	Finished          time.Time                  `json:"finished"`
	Graph             json.RawMessage            `json:"graph"`
	Deployments       []Deployment               `json:"deployments"`
	Baselines         map[string]json.RawMessage `json:"baselines"`
	InventoryComplete bool                       `json:"inventoryComplete"`
	Complete          bool                       `json:"complete"`
	Issues            []string                   `json:"issues,omitempty"`
}

type client struct {
	http        *http.Client
	base, token string
}

func (c client) get(ctx context.Context, path string, q url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/"+path, nil)
	if err != nil {
		return errors.New("invalid request")
	}
	req.URL.RawQuery = q.Encode()
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d", path, res.StatusCode)
	}
	const limit = 128 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return fmt.Errorf("%s: incomplete or oversized response", path)
	}
	if json.Unmarshal(b, out) != nil {
		return fmt.Errorf("%s: invalid JSON response", path)
	}
	return nil
}

var id = regexp.MustCompile("^[A-Za-z0-9_-]+$")
var ns = regexp.MustCompile("^[a-z0-9]([-a-z0-9]*[a-z0-9])?$")

func Collect(ctx context.Context, tr http.RoundTripper, base, token string, o Options) (Report, error) {
	r := Report{Requested: o.Cluster, Namespace: o.Namespace, Since: o.Since.UTC(), Started: time.Now().UTC(), Baselines: map[string]json.RawMessage{}, Deployments: []Deployment{}}
	if o.Cluster == "" || o.Since.IsZero() || !o.Since.Before(r.Started) || len(o.Namespace) > 63 || o.Namespace != "" && !ns.MatchString(o.Namespace) {
		return r, errors.New("invalid cluster, namespace or start time")
	}
	c := client{&http.Client{Transport: tr, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, base, token}
	var meta struct{ Version string }
	if err := c.get(ctx, "metadata", nil, &meta); err != nil {
		return r, err
	}
	if meta.Version == "" {
		return r, errors.New("Central version unavailable")
	}
	r.Version = meta.Version
	var list struct{ Clusters []Cluster }
	if err := c.get(ctx, "clusters", nil, &list); err != nil {
		return r, err
	}
	matches := 0
	for _, v := range list.Clusters {
		if v.ID == o.Cluster || v.Name == o.Cluster {
			matches++
			r.Cluster = v
		}
	}
	if matches != 1 || !id.MatchString(r.Cluster.ID) {
		return r, errors.New("cluster must match exactly one accessible cluster by ID or name")
	}
	q := url.Values{"since": {r.Since.Format(time.RFC3339Nano)}, "includePorts": {"true"}}
	if o.Namespace != "" {
		q.Set("query", "Namespace:"+strconv.Quote(o.Namespace))
	}
	if err := c.inventory(ctx, &r); err != nil {
		r.Issues = append(r.Issues, err.Error())
	} else {
		r.InventoryComplete = true
	}
	var graph json.RawMessage
	if err := c.get(ctx, "networkgraph/cluster/"+r.Cluster.ID, q, &graph); err != nil {
		r.Issues = append(r.Issues, err.Error())
	} else if !validGraph(graph, o.Namespace) {
		r.Issues = append(r.Issues, "invalid graph nodes or outgoing edges")
	} else {
		r.Graph = graph
		if !inventoryCoversGraph(graph, r.Deployments, o.Namespace) {
			r.Issues = append(r.Issues, "graph contains in-scope deployments missing from inventory")
		}
	}
	if !o.Baselines {
		r.Issues = append(r.Issues, "baseline GETs skipped: Central may create missing baselines")
	} else {
		for _, d := range r.Deployments {
			if ctx.Err() != nil {
				r.Issues = append(r.Issues, "baseline collection interrupted")
				break
			}
			var raw json.RawMessage
			if err := c.get(ctx, "networkbaseline/"+d.ID, nil, &raw); err != nil {
				r.Issues = append(r.Issues, err.Error())
				continue
			}
			var b struct {
				DeploymentID, ClusterID, Namespace string
				Peers, ForbiddenPeers              []json.RawMessage
			}
			if json.Unmarshal(raw, &b) != nil || b.DeploymentID != d.ID || b.ClusterID != d.ClusterID || b.Namespace != d.Namespace {
				r.Issues = append(r.Issues, "invalid baseline for "+d.ID)
				continue
			}
			r.Baselines[d.ID] = raw
		}
	}
	r.Finished = time.Now().UTC()
	r.Complete = len(r.Issues) == 0
	return r, nil
}

func (c client) inventory(ctx context.Context, r *Report) error {
	filter := "Cluster ID:" + r.Cluster.ID
	if r.Namespace != "" {
		filter += "+Namespace:" + strconv.Quote(r.Namespace)
	}
	seen := map[string]bool{}
	for offset := 0; ; {
		var page struct{ Deployments []Deployment }
		q := url.Values{"query": {filter}, "pagination.limit": {"100"}, "pagination.offset": {strconv.Itoa(offset)}}
		if err := c.get(ctx, "deployments", q, &page); err != nil {
			return err
		}
		if page.Deployments == nil {
			return errors.New("missing deployment inventory")
		}
		for _, d := range page.Deployments {
			if !id.MatchString(d.ID) || seen[d.ID] || d.ClusterID != r.Cluster.ID || d.Namespace == "" {
				return errors.New("invalid, duplicate or wrong-cluster deployment")
			}
			seen[d.ID] = true
			if r.Namespace == "" || d.Namespace == r.Namespace {
				r.Deployments = append(r.Deployments, d)
			}
		}
		offset += len(page.Deployments)
		if len(page.Deployments) < 100 {
			return nil
		}
	}
}

func inventoryCoversGraph(raw []byte, deployments []Deployment, namespace string) bool {
	var graph struct {
		Nodes []struct {
			Entity struct {
				ID, Type   string
				Deployment struct{ Namespace string }
			}
		}
	}
	if json.Unmarshal(raw, &graph) != nil {
		return false
	}
	ids := make(map[string]bool, len(deployments))
	for _, d := range deployments {
		ids[d.ID] = true
	}
	for _, n := range graph.Nodes {
		e := n.Entity
		if e.Type == "DEPLOYMENT" && (namespace == "" || e.Deployment.Namespace == namespace) && !ids[e.ID] {
			return false
		}
	}
	return true
}

func validGraph(raw []byte, namespace string) bool {
	var g struct {
		Nodes []struct {
			Entity struct {
				Type, ID   string
				Deployment struct{ Namespace string }
			}
			OutEdges map[int]*struct {
				Properties []struct {
					Port     uint16
					Protocol string
				}
			}
		}
	}
	if json.Unmarshal(raw, &g) != nil || g.Nodes == nil {
		return false
	}
	for _, n := range g.Nodes {
		if n.Entity.Type == "" || n.Entity.Type == "DEPLOYMENT" && n.Entity.ID == "" {
			return false
		}
		for target, b := range n.OutEdges {
			if target < 0 || target >= len(g.Nodes) || b == nil || len(b.Properties) == 0 {
				return false
			}
			if namespace != "" && n.Entity.Deployment.Namespace != namespace && g.Nodes[target].Entity.Deployment.Namespace != namespace {
				return false
			}
			for _, p := range b.Properties {
				if p.Protocol == "" {
					return false
				}
			}
		}
	}
	return true
}
