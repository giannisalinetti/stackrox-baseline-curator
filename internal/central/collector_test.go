package central

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInventoryPagination(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("query") != `Cluster ID:c1+Namespace:"shop"` || q.Get("pagination.limit") != "100" {
			t.Error("wrong scope or limit")
		}
		switch q.Get("pagination.offset") {
		case "0":
			page := make([]Deployment, 100)
			for i := range page {
				page[i] = Deployment{ID: fmt.Sprintf("d%d", i), ClusterID: "c1", Namespace: "shop"}
			}
			json.NewEncoder(w).Encode(map[string]any{"deployments": page})
		case "100":
			fmt.Fprint(w, `{"deployments":[{"id":"api","clusterId":"c1","namespace":"shop"}]}`)
		default:
			t.Error("unexpected page")
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	c := client{server.Client(), server.URL, "test"}
	r := Report{Cluster: Cluster{ID: "c1"}, Namespace: "shop"}
	if err := c.inventory(t.Context(), &r); err != nil || len(r.Deployments) != 101 {
		t.Fatalf("inventory=%d err=%v", len(r.Deployments), err)
	}
	graph := []byte(fixture(t, "graph"))
	if inventoryCoversGraph(graph, r.Deployments[:100], "shop") || !inventoryCoversGraph(graph, r.Deployments, "shop") {
		t.Error("missing target should invalidate coverage; a boundary peer should not")
	}
}

func TestCollect(t *testing.T) {
	graph, baseline, inventory := fixture(t, "graph"), fixture(t, "baseline"), fixture(t, "deployments")
	for _, tc := range []struct {
		name, namespace string
		count           int
		partial         bool
	}{
		{"cluster", "", 3, false}, {"boundary", "shop", 2, false}, {"incoming", "data", 1, false}, {"denied", "shop", 2, true}, {"safe-default", "shop", 2, true}, {"bad-index", "", 3, true}, {"wrong-baseline", "", 3, true}, {"redirect", "", 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-secret" {
					t.Errorf("unexpected method or auth")
				}
				q := r.URL.Query()
				switch r.URL.Path {
				case "/v1/metadata":
					fmt.Fprint(w, `{"version":"4.11.0"}`)
				case "/v1/clusters":
					fmt.Fprint(w, `{"clusters":[{"name":"lab","id":"c1"}]}`)
				case "/v1/networkgraph/cluster/c1":
					filter := ""
					if tc.namespace != "" {
						filter = fmt.Sprintf("Namespace:%q", tc.namespace)
					}
					if q.Get("query") != filter || q.Get("since") != "2025-01-01T00:00:00Z" || q.Get("includePorts") != "true" {
						t.Errorf("graph query %v", q)
					}
					if tc.name == "bad-index" {
						fmt.Fprint(w, strings.Replace(graph, `"1":`, `"9":`, 1))
						return
					}
					if tc.name == "redirect" {
						http.Redirect(w, r, "/unexpected", 302)
						return
					}
					fmt.Fprint(w, graph)
				case "/v1/deployments":
					if q.Get("pagination.offset") != "0" || !strings.HasPrefix(q.Get("query"), "Cluster ID:c1") {
						t.Error("wrong inventory query")
					}
					var page struct{ Deployments []Deployment }
					if err := json.Unmarshal([]byte(inventory), &page); err != nil {
						t.Error(err)
					}
					var scoped []Deployment
					for _, d := range page.Deployments {
						if tc.namespace == "" || tc.namespace == d.Namespace {
							scoped = append(scoped, d)
						}
					}
					json.NewEncoder(w).Encode(map[string]any{"deployments": scoped})
				case "/v1/networkbaseline/api", "/v1/networkbaseline/db", "/v1/networkbaseline/quiet":
					if tc.name == "safe-default" {
						t.Error("unexpected baseline initialization risk")
					}
					key := strings.TrimPrefix(r.URL.Path, "/v1/networkbaseline/")
					ns := "shop"
					if key == "db" {
						ns = "data"
					}
					if tc.namespace != "" && ns != tc.namespace {
						t.Error("out of scope read")
					}
					if tc.name == "denied" && key == "quiet" {
						http.Error(w, "test-secret", 403)
						return
					}
					if key == "api" || tc.name == "wrong-baseline" {
						fmt.Fprint(w, baseline)
						return
					}
					fmt.Fprintf(w, `{"deploymentId":%q,"namespace":%q,"clusterId":"c1","peers":[]}`, key, ns)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			}))
			defer server.Close()
			report, err := Collect(t.Context(), server.Client().Transport, server.URL, "test-secret", Options{Cluster: "lab", Namespace: tc.namespace, Since: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), Baselines: tc.name != "safe-default"})
			if err != nil || report.Complete == tc.partial || len(report.Deployments) != tc.count {
				t.Fatalf("err=%v issues=%v deployments=%v", err, report.Issues, report.Deployments)
			}
			if !tc.partial && (len(report.Baselines) != tc.count || string(report.Graph) != strings.TrimSpace(graph)) {
				t.Fatal("lost baseline, boundary peer or port")
			}
			data, _ := json.Marshal(report)
			if strings.Contains(string(data), "test-secret") {
				t.Error("credential leak")
			}
			t.Logf("namespace=%q deployments=%d baselines=%d complete=%v", tc.namespace, tc.count, len(report.Baselines), report.Complete)
		})
	}
}
