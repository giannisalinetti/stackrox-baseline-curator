package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

type fake func(Case) (string, error)

func (fn fake) Assess(_ context.Context, c Case) (string, error) { return fn(c) }

func response(c Case) (string, error) {
	signal, assessment := "insufficient_context", "insufficient_evidence"
	if c.Flow.Membership == "forbidden" {
		signal, assessment = "forbidden_observation", "suspicious"
	}
	if c.Flow.Membership == "baseline" && c.Reverse != nil && c.Reverse.Membership == "forbidden" {
		signal, assessment = "opposed_baselines", "suspicious"
	}
	return fmt.Sprintf(`{"connectionId":%q,"reverseId":%q,"signal":%q,"assessment":%q,"confidence":"medium","followUp":"ownership"}`, c.Flow.ID, c.Flow.ReverseID, signal, assessment), nil
}
func fixture(t *testing.T, name string) review.Evidence {
	t.Helper()
	e, err := review.Load("../review/testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func TestInvestigator(t *testing.T) {
	for _, name := range []string{"complete", "partial"} {
		e := fixture(t, name)
		r, err := Run(t.Context(), e, fake(response), 5)
		if err != nil || !r.Complete || r.Calls != 5 || len(r.Findings) != 5 {
			t.Fatal(err, r)
		}
		for i, f := range r.Findings {
			flow := e.Flows[i]
			suspicious := name == "complete" && flow.Port == 443 && flow.Observation == "observed"
			if (f.Assessment == "suspicious") != suspicious || f.Recommendation != "defer" || f.Connection != flow.ID {
				t.Fatal(f)
			}
			if suspicious && flow.Membership == "baseline" && (len(f.Evidence) != 2 || f.Evidence[1] != flow.ReverseID) {
				t.Fatal(f)
			}
		}
		if strings.Contains(string(r.Markdown(e)), "investigation not run") {
			t.Fatal("stale replay summary")
		}
	}
}
func TestGuardrails(t *testing.T) {
	e := fixture(t, "complete")
	inv := inventory{}
	for _, f := range e.Flows {
		inv[f.ID] = f
	}
	for _, f := range e.Flows {
		c := inv.lookup(f.ID)
		raw, _ := response(c)
		for _, bad := range []string{raw + " {}", strings.Replace(raw, f.ID, "invented", 1), `{"signal":"unexpected",` + raw[1:], `{"action":"exclude",` + raw[1:]} {
			if validate(c, bad).Failure == "" {
				t.Fatal("accepted", bad)
			}
		}
		if f.Membership == "baseline" && f.Port == 443 && c.Reverse != nil {
			if validate(c, strings.Replace(raw, "medium", "low", 1)).Assessment != "insufficient_evidence" {
				t.Fatal("low confidence")
			}
			c.Reverse = nil
			if validate(c, raw).Failure == "" {
				t.Fatal("accepted unsupported explanation")
			}
		}
	}
	r, err := Run(t.Context(), e, fake(func(Case) (string, error) { return "", errors.New("PRIVATE") }), 1)
	if len(r.Discrepancies) != 1 || !strings.Contains(string(r.Markdown(e)), "Observed baseline mismatch") {
		t.Fatal("inference failure hid a mismatch")
	}
	if err != nil || r.Complete || r.Calls != 1 || !strings.Contains(r.Findings[1].Failure, "budget") || strings.Contains(string(r.Markdown(e)), "PRIVATE") {
		t.Fatal(err, r)
	}
}
func TestProduction(t *testing.T) {
	for _, cfg := range []Config{{Provider: "openai"}, {Provider: "anthropic"}, {Provider: "openshift-ai", InferenceURL: "https://api.openai.com/v1"}, {Provider: "openshift-ai", InferenceURL: "http://vllm.ns.svc/v1"}} {
		cfg.Model = "demo"
		cfg.Token = "secret"
		if _, err := NewModel(cfg); err == nil {
			t.Fatal("unsafe config")
		}
	}
}
func TestAdapters(t *testing.T) {
	for _, provider := range []string{"anthropic", "openai", "openshift-ai"} {
		t.Run(provider, func(t *testing.T) {
			m, err := NewModel(Config{Provider: provider, Token: "secret", InferenceURL: "https://vllm.ns.svc/router/v1", Model: "demo", NonProduction: provider != "openshift-ai"})
			if err != nil {
				t.Fatal(err)
			}
			cl := m.(*client)
			path := "/v1/chat/completions"
			if provider == "anthropic" {
				path = "/v1/messages"
			}
			if provider == "openshift-ai" {
				path = "/router" + path
			}
			if !strings.HasSuffix(cl.endpoint, path) {
				t.Fatal(cl.endpoint)
			}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if r.Method != "POST" || !strings.Contains(string(b), "T1571") || strings.Contains(string(b), "secret") {
					t.Error("wrong request")
				}
				if provider == "anthropic" {
					if r.Header.Get("x-api-key") != "secret" {
						t.Error("missing key")
					}
					fmt.Fprint(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"}]}`)
				} else {
					if r.Header.Get("Authorization") != "Bearer secret" {
						t.Error("missing token")
					}
					fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"ok"}}]}`)
				}
			}))
			defer srv.Close()
			cl.http.Transport = srv.Client().Transport
			cl.endpoint = srv.URL + path
			result, err := m.Assess(t.Context(), Case{Reference: reference})
			if err != nil || result != "ok" {
				t.Fatal(result, err)
			}
		})
	}
}
func TestNoFallback(t *testing.T) {
	hits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "/other", 307)
	}))
	defer srv.Close()
	m, _ := NewModel(Config{Provider: "openshift-ai", Model: "demo", InferenceURL: "https://vllm.ns.svc/v1"})
	cl := m.(*client)
	cl.http.Transport = srv.Client().Transport
	cl.endpoint = srv.URL
	r, err := Run(t.Context(), fixture(t, "complete"), cl, 1)
	data, _ := json.Marshal(r)
	if err != nil || hits != 1 || r.Complete || !strings.Contains(string(data), "inference unavailable") {
		t.Fatal(err, hits, r)
	}
}

func TestOpus56(t *testing.T) {
	var reply string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model  string
			Max    int                     `json:"max_tokens"`
			Output struct{ Effort string } `json:"output_config"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "claude-opus-5-6" || body.Max != 4096 || body.Output.Effort != "low" {
			t.Error("wrong Opus request")
		}
		fmt.Fprint(w, reply)
	}))
	defer srv.Close()
	m, err := NewModel(Config{Provider: "anthropic", Model: "claude-opus-5-6", NonProduction: true, Token: "mock"})
	if err != nil {
		t.Fatal(err)
	}
	cl := m.(*client)
	cl.endpoint = srv.URL
	cl.http.Transport = srv.Client().Transport
	for i, body := range []string{
		`{"stop_reason":"end_turn","content":[{"type":"thinking"},{"type":"redacted_thinking"},{"type":"text","text":"ok"}]}`,
		`{"stop_reason":"max_tokens","content":[{"type":"text","text":"ok"}]}`,
		`{"stop_reason":"end_turn","content":[{"type":"thinking"}]}`,
		`{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"},{"type":"tool_use"}]}`,
		`{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"},{"type":"text","text":"extra"}]}`,
	} {
		reply = body
		got, err := m.Assess(t.Context(), Case{})
		if i == 0 && (err != nil || got != "ok") || i > 0 && (err == nil || got != "") {
			t.Fatal(i, got, err)
		}
	}
}
