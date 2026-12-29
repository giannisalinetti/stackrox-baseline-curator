package desired

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/investigate"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

func demo(t *testing.T) Capture {
	t.Helper()
	e, err := review.Load("../review/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	r := &investigate.Report{Complete: true}
	for _, f := range e.Flows {
		finding := investigate.Finding{Connection: f.ID, Assessment: "insufficient_evidence", Confidence: "low", Evidence: []string{f.ID}}
		if f.Port == 443 && f.ReverseID != "" {
			finding.Assessment = "suspicious"
			finding.Confidence = "medium"
			if f.Membership == "baseline" {
				finding.Evidence = append(finding.Evidence, f.ReverseID)
			}
		}
		r.Findings = append(r.Findings, finding)
	}
	return Capture{e, r}
}

func put(t *testing.T, file string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
}
func checkoutDemo(t *testing.T, c Capture, p review.Proposal, dir string) map[string]Manifest {
	t.Helper()
	plan, err := c.Plan(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Render(c.Markdown(), c.Investigation)
	if err != nil {
		t.Fatal(err)
	}
	b.Proposal, err = p.YAML()
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(dir, "reports/c1/_all", c.Metadata.RunID)
	if err = os.MkdirAll(filepath.Dir(report), 0700); err != nil {
		t.Fatal(err)
	}
	if err = b.Write(report); err != nil {
		t.Fatal(err)
	}
	for path, m := range plan {
		data, err := m.YAML()
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(dir, path), data)
	}
	return plan
}
func TestPreview(t *testing.T) {
	c := demo(t)
	p, err := c.Draft()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	base := t.TempDir()
	plan := checkoutDemo(t, c, p, root)
	if len(plan) != 2 {
		t.Fatal(plan)
	}
	var out bytes.Buffer
	if err = Preview(root, base, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "desired=untrusted") != 2 || strings.Contains(out.String(), ":8443") {
		t.Fatal(out.String())
	}
	checkoutDemo(t, c, p, base)
	out.Reset()
	if err = Preview(root, base, &out); err != nil || strings.Count(out.String(), "KEEP") != 2 {
		t.Fatal(err, out.String())
	}
	for path := range plan {
		if err = os.Remove(filepath.Join(root, path)); err != nil {
			t.Fatal(err)
		}
		if Preview(root, base, io.Discard) == nil {
			t.Fatal("one-sided release")
		}
		break
	}
	for path := range plan {
		if err = os.Remove(filepath.Join(root, path)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	out.Reset()
	if err = Preview(root, base, &out); err != nil || strings.Count(out.String(), "RELEASE") != 2 {
		t.Fatal(err, out.String())
	}
	if Preview(root, t.TempDir(), io.Discard) == nil {
		t.Fatal("new proposal missing both declarations")
	}
}
func TestGuardrails(t *testing.T) {
	c := demo(t)
	c.Investigation.Findings[0].Assessment = "insufficient_evidence"
	c.Investigation.Complete = false
	p, err := c.Draft()
	if err != nil {
		t.Fatal(err)
	}
	if plan, err := c.Plan(p); err != nil || len(plan) != 0 {
		t.Fatal(plan, err)
	}
	for i, d := range p.Spec.Recommendations {
		if d.Port == 443 && d.Peer.Type == "DEPLOYMENT" {
			p.Spec.Recommendations[i].Action = "include"
		}
	}
	if _, err = c.Plan(p); err == nil {
		t.Fatal("unresolved override")
	}
	for i := range p.Spec.Recommendations {
		d := &p.Spec.Recommendations[i]
		if d.Action == "include" {
			d.Rationale = "approved dependency"
			d.SupportingEvidence = "change-42"
		}
	}
	if plan, err := c.Plan(p); err != nil || len(plan) != 2 {
		t.Fatal(plan, err)
	}
	p.Spec.Recommendations[0].Port++
	if _, err = c.Plan(p); err == nil {
		t.Fatal("edited target")
	}
	c.Flows[0].Membership = "forbidden"
	if _, err = c.Draft(); err == nil {
		t.Fatal("tampered snapshot")
	}
}
func TestManifest(t *testing.T) {
	c := demo(t)
	p, _ := c.Draft()
	plan, err := c.Plan(p)
	if err != nil {
		t.Fatal(err)
	}
	for path, m := range plan {
		b, err := m.YAML()
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{string(b) + "unknown: true\n", string(b) + "kind: Other\n", string(b) + "---\n{}", strings.ReplaceAll(strings.ReplaceAll(string(b), "ingress: false", ""), "ingress: true", "")} {
			if _, err := Parse(path, []byte(bad)); err == nil {
				t.Fatal(bad)
			}
		}
		other := m.Spec.Peers[0]
		other.Port = 8443
		base := m
		base.Spec.Peers = []Peer{other}
		merged, err := Merge(base, m)
		if err != nil || len(merged.Spec.Peers) != 2 || merged.Spec.Peers[0] != other {
			t.Fatal(merged, err)
		}
	}
}

func TestReviewEdits(t *testing.T) {
	c := demo(t)
	p, err := c.Draft()
	if err != nil {
		t.Fatal(err)
	}
	base, head := t.TempDir(), t.TempDir()
	checkoutDemo(t, c, p, base)
	checkoutDemo(t, c, p, head)
	file := filepath.Join(head, "clusters/c1/shop/api.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"state: trusted", "state: untrusted\n      extra: true"} {
		put(t, file, bytes.Replace(data, []byte("state: untrusted"), []byte(change), 1))
		if Preview(head, base, io.Discard) == nil {
			t.Fatal("accepted altered manifest")
		}
	}
	put(t, file, data)
	proposal := filepath.Join(head, "reports/c1/_all", c.Metadata.RunID, "recommendations.yaml")
	data, err = os.ReadFile(proposal)
	if err != nil {
		t.Fatal(err)
	}
	put(t, proposal, append(data, '\n'))
	if Preview(head, base, io.Discard) == nil {
		t.Fatal("accepted altered history")
	}
}
