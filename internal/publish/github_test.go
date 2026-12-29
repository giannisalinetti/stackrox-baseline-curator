package publish

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/desired"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

// Emulate GitHub without allowing a test to reach the network.
type api struct {
	base                                              string
	manifest                                          string
	t                                                 *testing.T
	public, unprotected, loseResponse, edited, closed bool
	branch                                            string
	pr, refs, trees                                   int
}

var baseSHA = strings.Repeat("a", 40)
var treeSHA = strings.Repeat("b", 40)
var commitSHA = strings.Repeat("c", 40)
var reviewSHA = strings.Repeat("d", 40)

func (a *api) RoundTrip(req *http.Request) (*http.Response, error) {
	t := a.t
	path := strings.TrimPrefix(req.URL.Path, "/repos/team/private")
	if req.URL.Host != "api.github.com" || req.URL.Scheme != "https" || req.Header.Get("Authorization") != "Bearer test" {
		t.Fatal("bad destination or credential")
	}
	status := 200
	var got map[string]any
	if req.Method == "POST" {
		status = 201
		if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
	} else if req.Method != "GET" {
		t.Fatal("unexpected mutation", req.Method)
	}
	var result any
	repo := map[string]any{"full_name": "team/private", "visibility": "private", "private": !a.public}
	branch := a.branch
	base := a.base
	if base == "" {
		base = "main"
	}
	pr := func() any {
		state := "open"
		if a.closed {
			state = "closed"
		}
		return map[string]any{"number": 7, "state": state, "head": map[string]any{"ref": branch, "repo": repo}, "base": map[string]any{"ref": base, "repo": repo}}
	}
	switch req.Method + " " + path {
	case "GET ":
		result = repo
	case "GET /branches/" + base:
		result = map[string]any{"protected": !a.unprotected, "commit": object{baseSHA}}
	case "GET /pulls":
		q := req.URL.Query()
		if q.Get("head") != "team:"+branch || q.Get("base") != base || q.Get("state") != "all" {
			t.Fatal(q)
		}
		result = []any{}
		if a.pr > 0 {
			result = []any{pr()}
		}
	case "GET /git/ref/heads/" + branch:
		if a.refs == 0 {
			status = 404
			result = map[string]string{}
		} else {
			result = ref{"refs/heads/" + branch, object{reviewSHA}}
		}
	case "GET /git/commits/" + baseSHA:
		result = map[string]any{"tree": object{treeSHA}}
	case "GET /git/commits/" + reviewSHA:
		tree := commitSHA
		if a.edited {
			tree = treeSHA
		}
		result = map[string]any{"tree": object{tree}, "parents": []object{{baseSHA}}}
	case "GET /git/trees/" + treeSHA:
		result = map[string]any{"tree": []any{}}
	case "POST /git/trees":
		a.trees++
		if got["base_tree"] != treeSHA {
			t.Fatal("not based on main")
		}
		files := got["tree"].([]any)
		if a.manifest != "" {
			if len(files) != 4 {
				t.Fatal(files)
			}
			file := files[3].(map[string]any)
			if file["path"] != a.manifest {
				t.Fatal(file)
			}
			if _, err := desired.Parse(a.manifest, []byte(file["content"].(string))); err != nil {
				t.Fatal(err)
			}
		} else if len(files) != 3 {
			t.Fatal(files)
		}
		for i, name := range []string{"analysis.md", "evidence.json", "recommendations.yaml"} {
			file := files[i].(map[string]any)
			if file["path"] != "reports/c1/shop/run-1/"+name || file["content"] != name || file["mode"] != "100644" {
				t.Fatal(file)
			}
		}
		result = object{commitSHA}
	case "POST /git/commits":
		if got["tree"] != commitSHA || got["parents"].([]any)[0] != baseSHA {
			t.Fatal(got)
		}
		result = object{reviewSHA}
	case "POST /git/refs":
		if got["ref"] != "refs/heads/"+branch || got["sha"] != reviewSHA || a.refs > 0 {
			t.Fatal("unexpected branch write", got)
		}
		a.refs++
		if a.loseResponse {
			return nil, fmt.Errorf("private response lost")
		}
		result = ref{"refs/heads/" + branch, object{reviewSHA}}
	case "POST /pulls":
		if got["base"] != base || got["head"] != branch || a.refs != 1 {
			t.Fatal(got)
		}
		a.pr++
		result = pr()
	default:
		t.Fatal("unexpected API operation", req.Method, path)
	}
	data, _ := json.Marshal(result)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
}

func TestPublication(t *testing.T) {
	for _, tc := range []string{"snapshot", "job", "public", "unprotected", "interrupted", "edited", "closed", "bad-path"} {
		t.Run(tc, func(t *testing.T) {
			g, err := New("team/private", "test")
			if err != nil {
				t.Fatal(err)
			}
			a := &api{t: t, public: tc == "public", unprotected: tc == "unprotected", branch: "curator/c1/shop/run-1"}
			g.client.Transport = a
			uid := ""
			if tc == "job" {
				uid = "abc-123"
				a.branch = "curator/c1/shop/job-" + uid
			}
			m := review.Metadata{ClusterID: "c1", Namespace: "shop", RunID: "run-1"}
			if tc == "bad-path" {
				m.Namespace = "../main"
			}
			b := review.Bundle{Analysis: []byte("analysis.md"), Evidence: []byte("evidence.json"), Proposal: []byte("recommendations.yaml")}
			send := func() (int, error) { return g.Publish(t.Context(), m, b, uid) }
			switch tc {
			case "bad-path", "public", "unprotected":
				if _, err := send(); err == nil || a.trees != 0 {
					t.Fatal("unsafe publication")
				}
				return
			case "interrupted", "edited":
				a.loseResponse = true
				if _, err := send(); err == nil || strings.Contains(err.Error(), "private response") {
					t.Fatal("lost response", err)
				}
				a.loseResponse = false
				if tc == "edited" {
					a.edited = true
					if _, err := send(); err == nil || a.pr != 0 || a.refs != 1 {
						t.Fatal("overwrote edits")
					}
					return
				}
			}
			if n, err := send(); n != 7 || err != nil {
				t.Fatal(n, err)
			}
			trees := a.trees
			a.edited = true
			a.closed = tc == "closed"
			if tc == "job" {
				m.RunID = "run-2"
			}
			n, err := send()
			if a.closed && err == nil || !a.closed && (err != nil || n != 7) || a.pr != 1 || a.refs != 1 || a.trees != trees {
				t.Fatal("retry changed review", n, err)
			}
		})
	}
}

func TestPublishManifestOnProtectedBranch(t *testing.T) {
	for _, name := range []string{"", "../main", "curator/test", "a?b", "foo//bar"} {
		if _, err := NewBranch("team/private", "test", name); err == nil {
			t.Fatal(name)
		}
	}
	g, err := NewBranch("team/private", "test", "protected/reviews")
	if err != nil {
		t.Fatal(err)
	}
	m := desired.Manifest{APIVersion: review.Version, Kind: "NetworkBaseline", Metadata: desired.Metadata{Name: "api", Namespace: "shop"}, Spec: desired.Spec{ClusterID: "c1", DeploymentID: "api", Peers: []desired.Peer{{Peer: review.Peer{ID: "db", Type: "DEPLOYMENT"}, Protocol: "L4_PROTOCOL_TCP", Port: 443, State: "untrusted", DecisionID: "decision-1", RunID: "run-1"}}}}
	a := &api{t: t, base: "protected/reviews", branch: "curator/c1/shop/run-1", manifest: m.Path()}
	g.client.Transport = a
	b := review.Bundle{Analysis: []byte("analysis.md"), Evidence: []byte("evidence.json"), Proposal: []byte("recommendations.yaml")}
	for range 2 {
		if _, err := g.PublishPlan(t.Context(), review.Metadata{ClusterID: "c1", Namespace: "shop", RunID: "run-1"}, b, "", map[string]desired.Manifest{m.Path(): m}); err != nil {
			t.Fatal(err)
		}
	}
	if a.trees != 1 || a.pr != 1 {
		t.Fatal("duplicate review")
	}
}
