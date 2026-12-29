package main

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/central"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/investigate"
)

// Exercise the actual CLI, ADK runner, TLS provider and review files together.
func TestAnalyze(t *testing.T) {
	raw, err := os.ReadFile("../../internal/review/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	var capture central.Report
	if err := json.Unmarshal(raw, &capture); err != nil {
		t.Fatal(err)
	}
	centralServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer central-secret" {
			t.Error("wrong Central credentials or method")
			w.WriteHeader(403)
			return
		}
		var data any
		switch r.URL.Path {
		case "/v1/metadata":
			data = map[string]string{"version": capture.Version}
		case "/v1/clusters":
			data = map[string]any{"clusters": []central.Cluster{capture.Cluster}}
		case "/v1/deployments":
			data = map[string]any{"deployments": capture.Deployments}
		case "/v1/networkgraph/cluster/c1":
			data = capture.Graph
		default:
			b, ok := capture.Baselines[strings.TrimPrefix(r.URL.Path, "/v1/networkbaseline/")]
			if !ok {
				t.Error("unexpected Central request")
				w.WriteHeader(404)
				return
			}
			data = b
		}
		json.NewEncoder(w).Encode(data)
	}))
	defer centralServer.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("wrong endpoint or auth")
		}
		var body struct{ Messages []struct{ Content string } }
		var c investigate.Case
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 || json.Unmarshal([]byte(body.Messages[1].Content), &c) != nil {
			t.Error("bad request")
			w.WriteHeader(400)
			return
		}
		reply := map[string]string{"connectionId": c.Flow.ID, "reverseId": c.Flow.ReverseID, "confidence": "medium", "followUp": "timing", "assessment": "insufficient_evidence", "signal": "insufficient_context"}
		if c.Flow.Membership == "forbidden" && c.Flow.Observation == "observed" {
			reply["assessment"] = "suspicious"
			reply["signal"] = "forbidden_observation"
		}
		if c.Flow.Membership == "baseline" && c.Reverse != nil && c.Reverse.Membership == "forbidden" {
			reply["assessment"] = "suspicious"
			reply["signal"] = "opposed_baselines"
		}
		data, _ := json.Marshal(reply)
		json.NewEncoder(w).Encode(map[string]any{"usage": map[string]int{"prompt_tokens": 321, "completion_tokens": 42}, "choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": string(data)}}}})
	}))
	defer server.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CURATOR_MODEL", "mock")
	t.Setenv("CURATOR_INFERENCE_URL", server.URL+"/v1")
	t.Setenv("CURATOR_MODEL_TOKEN", "test-secret")
	t.Setenv("ROX_CENTRAL_ADDRESS", centralServer.URL)
	t.Setenv("ROX_READ_TOKEN", "central-secret")
	centralCA := filepath.Join(dir, "central.pem")
	if err := os.WriteFile(centralCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: centralServer.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	var liveLog strings.Builder
	live := filepath.Join(dir, "live")
	if err := run([]string{"analyze", "-cluster", "c1", "-non-production", "-central-ca", centralCA, "-ca", ca, "-allow-baseline-initialization", "-out", live}, &liveLog); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(liveLog.String(), "Collecting Central evidence") || !strings.Contains(liveLog.String(), "calls=5") || strings.Contains(liveLog.String(), "central-secret") {
		t.Fatal("unexpected live logs")
	}
	if _, err := os.Stat(filepath.Join(live, "snapshot.json")); !os.IsNotExist(err) {
		t.Fatal("raw snapshot written")
	}
	for _, limit := range []string{"5", "1", "2"} {
		out := filepath.Join(dir, limit)
		var logs strings.Builder
		args := []string{"analyze", "-snapshot", "../../internal/review/testdata/complete.json", "-non-production", "-ca", ca, "-out", out, "-max-calls", limit}
		if limit == "2" {
			args = append(args, "-quiet")
		}
		err := run(args, &logs)
		got := logs.String()
		var preview strings.Builder
		if err := run([]string{"reconcile", "--once", "--dry-run", "--root", out, "--base", t.TempDir()}, &preview); err != nil {
			t.Fatal(err)
		}
		if (limit == "5") != (strings.Count(preview.String(), "desired=untrusted") == 2) {
			t.Fatal(preview.String())
		}
		for _, private := range []string{"test-secret", server.URL, "insufficient_context", "connectionId", "L4_PROTOCOL_TCP"} {
			if strings.Contains(got, private) {
				t.Fatal("sensitive content in logs")
			}
		}
		if limit == "5" {
			for _, want := range []string{"provider=openshift-ai", "model=mock", "ADK investigator started", "Baseline mismatch", "input_tokens=321", "output_tokens=42", "assessment=suspicious", "Review written", "deferred=3", "proposed_exclusions=2"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %s: %s", want, got)
				}
			}
			if strings.Count(got, "Requesting model assessment") != 5 || strings.Count(got, "Assessment validated") != 5 {
				t.Fatal(got)
			}
		}
		if limit == "2" && (strings.Contains(got, "level=INFO") || !strings.Contains(got, "budget exhausted")) {
			t.Fatal(got)
		}
		if (err == nil) != (limit == "5") {
			t.Fatal(limit, err)
		}
		for _, name := range []string{"analysis.md", "evidence.json", "recommendations.yaml"} {
			data, err := os.ReadFile(filepath.Join(out, name))
			if err != nil || strings.Contains(string(data), "test-secret") {
				t.Fatal(name, err)
			}
			if name == "analysis.md" {
				want := "2 suspicious"
				if limit == "1" {
					want = "4 unassessed"
				}
				if limit == "2" {
					want = "3 unassessed"
				}
				if !strings.Contains(string(data), want) {
					t.Fatal(string(data))
				}
			}
			wantDeferred := 5
			if limit == "5" {
				wantDeferred = 3
			}
			if name == "recommendations.yaml" && strings.Count(string(data), `"action":"defer"`) != wantDeferred {
				t.Fatal("unexpected action")
			}
		}
	}
}

func TestRejectAmbiguousInput(t *testing.T) {
	t.Setenv("CURATOR_GITHUB_TOKEN", "")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-cluster", "live", "-snapshot", "capture.json"}, "exactly one"},
		{[]string{"-snapshot", "capture.json", "-namespace", "different"}, "cannot modify"},
		{[]string{"-cluster", "live", "-since", "2026-01-01T12:00:00Z", "-lookback", "10m"}, "either"},
		{[]string{"-cluster", "live", "-publish", "owner/repo"}, "CURATOR_GITHUB_TOKEN"},
	} {
		var logs strings.Builder
		err := run(append([]string{"analyze", "-out", filepath.Join(t.TempDir(), "review")}, tc.args...), &logs)
		if err == nil || !strings.Contains(err.Error(), tc.want) || logs.Len() != 0 {
			t.Fatalf("%v: %v", tc.args, err)
		}
	}
}

func TestRejectLiveReconcile(t *testing.T) {
	for _, args := range [][]string{{"reconcile"}, {"reconcile", "--once"}, {"reconcile", "--dry-run"}} {
		var output strings.Builder
		if err := run(args, &output); err == nil || !strings.Contains(err.Error(), "only reconcile") {
			t.Fatal(args, err)
		}
	}
}
