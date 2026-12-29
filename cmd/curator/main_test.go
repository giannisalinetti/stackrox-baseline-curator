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

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/investigate"
)

// Exercise the actual CLI, ADK runner, TLS provider and review files together.
func TestAnalyze(t *testing.T) {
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
	for _, limit := range []string{"5", "1", "2"} {
		out := filepath.Join(dir, limit)
		var logs strings.Builder
		args := []string{"analyze", "-snapshot", "../../internal/review/testdata/complete.json", "-non-production", "-ca", ca, "-out", out, "-max-calls", limit}
		if limit == "2" {
			args = append(args, "-quiet")
		}
		err := run(args, &logs)
		got := logs.String()
		for _, private := range []string{"test-secret", server.URL, "insufficient_context", "connectionId", "L4_PROTOCOL_TCP"} {
			if strings.Contains(got, private) {
				t.Fatal("sensitive content in logs")
			}
		}
		if limit == "5" {
			for _, want := range []string{"provider=openshift-ai", "model=mock", "ADK investigator started", "Baseline mismatch", "input_tokens=321", "output_tokens=42", "assessment=suspicious", "Review written", "deferred=5"} {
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
				want := "1 suspicious"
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
			if name == "recommendations.yaml" && strings.Count(string(data), `"action":"defer"`) != 5 {
				t.Fatal("unexpected action")
			}
		}
	}
}
