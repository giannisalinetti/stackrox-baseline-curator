package review

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/central"
)

func snapshot(t *testing.T, name string) central.Report {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var r central.Report
	if err = json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}
func build(t *testing.T, r central.Report) Evidence {
	t.Helper()
	e, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestFreshInventory(t *testing.T) {
	r := snapshot(t, "complete")
	first := build(t, r)
	second := build(t, snapshot(t, "partial"))
	if !first.Complete || second.Complete || len(first.Flows) != 5 || len(second.Flows) != 5 || first.Metadata.RunID == second.Metadata.RunID {
		t.Fatal("incorrect coverage or run identity")
	}
	if !bytes.Equal(first.Markdown(), build(t, r).Markdown()) {
		t.Fatal("unstable replay")
	}
	decisions := second.Draft().Spec.Recommendations
	if len(decisions) != 5 {
		t.Fatal("missing decisions")
	}
	seen := map[string]bool{}
	for i, f := range first.Flows {
		next := second.Flows[i]
		if f.ID != next.ID || seen[f.ID] || next.Target != f.Target {
			t.Fatal("unstable or duplicate connection")
		}
		seen[f.ID] = true
		d := decisions[i]
		if d.Action != "defer" || d.Target != f.Target || len(d.EvidenceRefs) != 1 || d.EvidenceRefs[0] != f.ID {
			t.Fatal(d)
		}
		switch f.DeploymentID {
		case "quiet":
			if f.Observation != "not observed" || f.Membership != "baseline" || f.ReverseID != "" {
				t.Fatal(f)
			}
		case "api":
			if f.Ingress || f.Membership != "baseline" || len(f.Sources) != 2 || f.ReverseID == "" {
				t.Fatal(f)
			}
		case "db":
			expected := map[uint16]string{443: "forbidden", 8443: "absent"}
			if !f.Ingress || f.Membership != expected[f.Port] || next.Membership != "unknown" || f.ReverseID == "" {
				t.Fatal(f, next)
			}
		default:
			t.Fatal(f)
		}
	}
}

func TestBoundaryAndSanitization(t *testing.T) {
	r := snapshot(t, "partial")
	r.Namespace = "shop"
	r.Deployments = []central.Deployment{r.Deployments[0], r.Deployments[2]}
	r.Issues = []string{"PRIVATE"}
	r.Graph = bytes.ReplaceAll(r.Graph, []byte(`"name": "db"`), []byte(`"name": "PRIVATE"`))
	e := build(t, r)
	if len(e.Flows) != 3 {
		t.Fatal(e)
	}
	for _, f := range e.Flows {
		if f.DeploymentID == "db" || f.ReverseID != "" {
			t.Fatal(f)
		}
	}
	y, err := e.Draft().YAML()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range [][]byte{y, data, e.Markdown()} {
		if bytes.Contains(output, []byte("PRIVATE")) {
			t.Fatal("leaked raw data")
		}
	}
	if bytes.Count(y, []byte(`"action":"defer"`)) != 3 || !strings.Contains(string(e.Markdown()), "Uncertain") {
		t.Fatal("missing dispositions")
	}
}

func TestMissingGraphAndConflict(t *testing.T) {
	r := snapshot(t, "complete")
	r.Graph = nil
	r.Baselines["api"] = bytes.Replace(r.Baselines["api"], []byte(`"peers":`), []byte(`"forbiddenPeers":[{"entity":{"info":{"type":"DEPLOYMENT","id":"db"}},"properties":[{"port":443,"protocol":"L4_PROTOCOL_TCP"}]}],"peers":`), 1)
	e := build(t, r)
	if e.GraphAvailable || e.Complete || len(e.Flows) != 4 {
		t.Fatal(e)
	}
	for _, f := range e.Flows {
		if f.Observation != "unknown" || f.DeploymentID == "api" && f.Port == 443 && f.Membership != "conflict" {
			t.Fatal(f)
		}
	}
}

func TestRejectInvalidInputs(t *testing.T) {
	r := snapshot(t, "complete")
	r.Graph = bytes.Replace(r.Graph, []byte(`"1":`), []byte(`"99":`), 1)
	if _, err := Build(r); err == nil {
		t.Fatal("accepted invalid index")
	}
	r = snapshot(t, "complete")
	r.Baselines["api"] = r.Baselines["db"]
	if _, err := Build(r); err == nil {
		t.Fatal("accepted wrong baseline")
	}
}

func TestReviewAPIVersion(t *testing.T) {
	const want = "baselinecurator.io/v1alpha1"
	e := build(t, snapshot(t, "complete"))
	p := e.Draft()
	data, err := p.YAML()
	if err != nil {
		t.Fatal(err)
	}
	if e.APIVersion != want || p.APIVersion != want || !bytes.HasPrefix(data, []byte("apiVersion: "+want+"\n")) {
		t.Fatal("unexpected evidence or proposal API version")
	}
}
