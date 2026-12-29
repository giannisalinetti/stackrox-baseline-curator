// Package publish creates review-only PRs via GitHub's Git data API. It never
// checks out repository content, updates an existing ref, or merges a PR.
package publish

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/desired"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

type GitHub struct {
	repo, token, base string
	client            *http.Client
}

var component = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)
var sha = regexp.MustCompile(`^[a-f0-9]{40}$`)

func New(repo, token string) (*GitHub, error) {
	return NewBranch(repo, token, "main")
}
func NewBranch(repo, token, base string) (*GitHub, error) {
	for _, part := range strings.Split(base, "/") {
		if !component.MatchString(part) || strings.Contains(part, "..") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return nil, errors.New("invalid protected branch")
		}
	}
	if strings.HasPrefix(base, "curator/") {
		return nil, errors.New("protected branch cannot be a proposal branch")
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || !component.MatchString(owner) || !component.MatchString(name) || strings.TrimSpace(token) == "" {
		return nil, errors.New("publishing requires -publish owner/repo and CURATOR_GITHUB_TOKEN")
	}
	return &GitHub{repo, token, base, &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type statusError int

func (s statusError) Error() string { return fmt.Sprintf("GitHub HTTP %d", s) }

func (g *GitHub) request(ctx context.Context, path string, body, out any) error {
	method, want := http.MethodGet, 200
	var payload []byte
	if body != nil {
		method, want = http.MethodPost, 201
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com/repos/"+g.repo+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	res, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub %s %s: connection failed", method, path)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		return fmt.Errorf("%s %s: %w", method, path, statusError(res.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil || json.Unmarshal(data, out) != nil {
		return errors.New("invalid GitHub response")
	}
	return nil
}

type object struct{ SHA string }
type ref struct {
	Ref    string
	Object object
}
type pull struct {
	Number     int
	State      string
	Head, Base struct {
		Ref  string
		Repo struct {
			FullName string `json:"full_name"`
		}
	}
}

func (g *GitHub) verify(pr pull, branch string) (int, error) {
	if pr.Number <= 0 || pr.Head.Ref != branch || pr.Base.Ref != g.base || !strings.EqualFold(pr.Head.Repo.FullName, g.repo) || !strings.EqualFold(pr.Base.Repo.FullName, g.repo) {
		return 0, errors.New("unexpected pull request identity")
	}
	if pr.State != "open" {
		return 0, fmt.Errorf("review #%d already closed; refusing to republish", pr.Number)
	}
	return pr.Number, nil
}
func (g *GitHub) lookup(ctx context.Context, branch string) (int, error) {
	owner, _, _ := strings.Cut(g.repo, "/")
	var prs []pull
	if err := g.request(ctx, "/pulls?state=all&base="+url.QueryEscape(g.base)+"&head="+url.QueryEscape(owner+":"+branch), nil, &prs); err != nil {
		return 0, err
	}
	if prs == nil || len(prs) > 1 {
		return 0, errors.New("ambiguous review lookup")
	}
	if len(prs) == 0 {
		return 0, nil
	}
	return g.verify(prs[0], branch)
}

// Publish uses a create-only ref as the concurrency boundary. A retry can
// complete a missing PR only if the existing tree equals the proposed tree.
func (g *GitHub) Publish(ctx context.Context, m review.Metadata, b review.Bundle, jobUID string) (int, error) {
	return g.PublishPlan(ctx, m, b, jobUID, nil)
}
func (g *GitHub) PublishPlan(ctx context.Context, m review.Metadata, b review.Bundle, jobUID string, plan map[string]desired.Manifest) (int, error) {
	scope := "_all"
	if m.Namespace != "" {
		scope = m.Namespace
	}
	for _, part := range []string{m.ClusterID, scope, m.RunID} {
		if !component.MatchString(part) || strings.Contains(part, "..") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return 0, errors.New("invalid review path")
		}
	}
	key := m.RunID
	if jobUID != "" {
		if !component.MatchString(jobUID) || strings.Contains(jobUID, ".") {
			return 0, errors.New("invalid job UID")
		}
		key = "job-" + jobUID
	}
	prefix := m.ClusterID + "/" + scope + "/"
	branch := "curator/" + prefix + key
	dir := "reports/" + prefix + m.RunID + "/"
	var repo struct {
		Visibility string
		Private    bool
		FullName   string `json:"full_name"`
	}
	if err := g.request(ctx, "", nil, &repo); err != nil {
		return 0, err
	}
	if !repo.Private || repo.Visibility != "private" || !strings.EqualFold(repo.FullName, g.repo) {
		return 0, errors.New("requires an exact, private GitHub repository")
	}
	var main struct {
		Protected bool
		Commit    object
	}
	if err := g.request(ctx, "/branches/"+url.PathEscape(g.base), nil, &main); err != nil {
		return 0, err
	}
	if !main.Protected || !sha.MatchString(main.Commit.SHA) {
		return 0, errors.New("requires initialized, protected target branch")
	}
	if n, err := g.lookup(ctx, branch); err != nil || n != 0 {
		return n, err
	}
	var existing ref
	err := g.request(ctx, "/git/ref/heads/"+branch, nil, &existing)
	missing := errors.Is(err, statusError(404))
	if err != nil && !missing {
		return 0, err
	}
	var base struct{ Tree object }
	if err := g.request(ctx, "/git/commits/"+main.Commit.SHA, nil, &base); err != nil {
		return 0, err
	}
	if !sha.MatchString(base.Tree.SHA) {
		return 0, errors.New("invalid base tree")
	}
	entry := func(name string, data []byte) map[string]string {
		return map[string]string{"path": dir + name, "mode": "100644", "type": "blob", "content": string(data)}
	}
	entries := []map[string]string{entry("analysis.md", b.Analysis), entry("evidence.json", b.Evidence), entry("recommendations.yaml", b.Proposal)}
	paths := make([]string, 0, len(plan))
	for path := range plan {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		patch := plan[path]
		if err := patch.Validate(path); err != nil {
			return 0, err
		}
		if patch.Spec.ClusterID != m.ClusterID || m.Namespace != "" && patch.Metadata.Namespace != m.Namespace {
			return 0, errors.New("manifest outside review scope")
		}
		for _, p := range patch.Spec.Peers {
			if p.RunID != m.RunID {
				return 0, errors.New("wrong proposal run")
			}
		}
		merged, err := g.merge(ctx, base.Tree.SHA, patch)
		if err != nil {
			return 0, err
		}
		data, err := merged.YAML()
		if err != nil {
			return 0, err
		}
		entries = append(entries, map[string]string{"path": path, "mode": "100644", "type": "blob", "content": string(data)})
	}
	var tree object
	if err := g.request(ctx, "/git/trees", map[string]any{"base_tree": base.Tree.SHA, "tree": entries}, &tree); err != nil {
		return 0, err
	}
	if !sha.MatchString(tree.SHA) || tree.SHA == base.Tree.SHA {
		return 0, errors.New("invalid or unchanged review tree")
	}
	title := "Network baseline review: " + prefix + m.RunID
	if missing {
		var commit object
		if err := g.request(ctx, "/git/commits", map[string]any{"message": title, "tree": tree.SHA, "parents": []string{main.Commit.SHA}}, &commit); err != nil {
			return 0, err
		}
		if !sha.MatchString(commit.SHA) {
			return 0, errors.New("invalid review commit")
		}
		name := "refs/heads/" + branch
		var created ref
		if err := g.request(ctx, "/git/refs", map[string]string{"ref": name, "sha": commit.SHA}, &created); err != nil {
			return 0, err
		}
		if created.Ref != name || created.Object.SHA != commit.SHA {
			return 0, errors.New("unexpected review ref")
		}
	} else {
		if existing.Ref != "refs/heads/"+branch || !sha.MatchString(existing.Object.SHA) {
			return 0, errors.New("invalid existing ref")
		}
		var tip struct {
			Tree    object
			Parents []object
		}
		if err := g.request(ctx, "/git/commits/"+existing.Object.SHA, nil, &tip); err != nil {
			return 0, err
		}
		if tip.Tree.SHA != tree.SHA || len(tip.Parents) != 1 || tip.Parents[0] != main.Commit {
			return 0, errors.New("existing branch differs; preserving it for manual review")
		}
	}
	var pr pull
	if err := g.request(ctx, "/pulls", map[string]string{"head": branch, "base": g.base, "title": title, "body": "Review " + dir + "analysis.md for coverage and uncertainty. Check clusters/ for proposed managed state and reverse effects. Reports are advisory. No changes were applied."}, &pr); err != nil {
		return 0, err
	}
	return g.verify(pr, branch)
}

// Resolve each path against the pinned tree. A failed or truncated listing
// cannot be interpreted as permission to replace an existing declaration.
func (g *GitHub) merge(ctx context.Context, id string, patch desired.Manifest) (desired.Manifest, error) {
	parts := strings.Split(patch.Path(), "/")
	for i, name := range parts {
		var tree struct {
			Truncated bool
			Tree      []struct{ Path, Mode, Type, SHA string }
		}
		if err := g.request(ctx, "/git/trees/"+id, nil, &tree); err != nil {
			return patch, err
		}
		if tree.Truncated || tree.Tree == nil {
			return patch, errors.New("incomplete Git tree")
		}
		found := false
		for _, e := range tree.Tree {
			if e.Path != name {
				continue
			}
			leaf := i == len(parts)-1
			if !sha.MatchString(e.SHA) || leaf && (e.Type != "blob" || e.Mode != "100644") || !leaf && e.Type != "tree" {
				return patch, errors.New("unsafe manifest path")
			}
			found = true
			id = e.SHA
			break
		}
		if !found {
			return patch, nil
		}
	}
	var blob struct{ Content, Encoding string }
	if err := g.request(ctx, "/git/blobs/"+id, nil, &blob); err != nil {
		return patch, err
	}
	data, err := base64.StdEncoding.DecodeString(blob.Content)
	if err != nil || blob.Encoding != "base64" {
		return patch, errors.New("invalid manifest blob")
	}
	base, err := desired.Parse(patch.Path(), data)
	if err != nil {
		return patch, err
	}
	return desired.Merge(base, patch)
}
