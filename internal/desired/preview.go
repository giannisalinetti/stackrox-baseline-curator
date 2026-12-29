package desired

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

type key struct {
	Cluster string
	Target  review.Target
}
type record struct {
	Peer                  Peer
	Namespace, Membership string
}
type link struct{ run, decision string }
type intent struct {
	Key    key
	Record record
}
type checkout struct {
	local    bool
	managed  map[key]record
	proposed map[link]intent
	reports  map[string][32]byte
}

func read(root fs.FS, file string) ([]byte, error) {
	f, err := root.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const max = 32 << 20
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > max {
		return nil, fmt.Errorf("invalid input %s", file)
	}
	return io.ReadAll(io.LimitReader(f, max+1))
}

func load(dir string) (checkout, error) {
	c := checkout{managed: map[key]record{}, proposed: map[link]intent{}, reports: map[string][32]byte{}}
	if dir == "" {
		return c, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return c, err
	}
	defer root.Close()
	files := root.FS()
	// Index by run, not by current owner: different reports can cover the same connection.
	evidence := c.proposed
	folders := []string{"reports", "clusters"}

	if _, err := root.Lstat("evidence.json"); err == nil {
		if _, err := root.Lstat("reports"); !errors.Is(err, fs.ErrNotExist) {
			return c, errors.New("ambiguous report layout")
		}
		folders[0] = "evidence.json"
		c.local = true
	}
	for _, folder := range folders {
		if _, err := root.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		err := fs.WalkDir(files, folder, func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("non-regular input %s", file)
			}
			if folder != "clusters" {
				switch path.Base(file) {
				case "analysis.md", "recommendations.yaml":
					if _, err := root.Lstat(path.Dir(file) + "/evidence.json"); err != nil {
						return fmt.Errorf("missing evidence for %s", file)
					}
					return nil
				case "evidence.json":
				default:
					return fmt.Errorf("unexpected report file %s", file)
				}
			}
			data, err := read(files, file)
			if err != nil {
				return err
			}
			if folder != "clusters" {
				var capture Capture
				if err := decode(data, &capture); err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
				m := capture.Metadata
				scope := m.Namespace
				if scope == "" {
					scope = "_all"
				}
				if _, exists := c.reports[m.RunID]; !c.local && file != "reports/"+m.ClusterID+"/"+scope+"/"+m.RunID+"/evidence.json" || exists {
					return fmt.Errorf("invalid report location %s", file)
				}
				raw := data
				proposalFile := path.Join(path.Dir(file), "recommendations.yaml")
				if info, err := root.Lstat(proposalFile); err != nil || !info.Mode().IsRegular() {
					return errors.New("missing or unsafe proposal")
				}
				data, err = read(files, proposalFile)
				if err != nil {
					return err
				}
				c.reports[m.RunID] = sha256.Sum256(append(raw, data...))
				var p review.Proposal
				if err = decode(data, &p); err != nil {
					return fmt.Errorf("%s proposal: %w", file, err)
				}
				plan, err := capture.Plan(p)
				if err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
				membership := map[string]string{}
				for i, decision := range p.Spec.Recommendations {
					membership[decision.ID] = capture.Flows[i].Membership
				}
				for _, manifest := range plan {
					for _, peer := range manifest.Spec.Peers {
						evidence[link{peer.RunID, peer.DecisionID}] = intent{key{m.ClusterID, peer.target(manifest.Spec.DeploymentID)}, record{peer, manifest.Metadata.Namespace, membership[peer.DecisionID]}}
					}
				}
				return nil
			}
			if strings.Count(file, "/") != 3 {
				return fmt.Errorf("unexpected manifest path %s", file)
			}
			m, err := Parse(file, data)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			for _, peer := range m.Spec.Peers {
				k := key{m.Spec.ClusterID, peer.target(m.Spec.DeploymentID)}
				bound, ok := evidence[link{peer.RunID, peer.DecisionID}]
				r := bound.Record
				if !ok || bound.Key != k || r.Peer != peer || r.Namespace != m.Metadata.Namespace {
					return fmt.Errorf("%s: missing or inconsistent evidence for %s", file, peer.DecisionID)
				}
				if _, dup := c.managed[k]; dup {
					return fmt.Errorf("duplicate target in %s", file)
				}
				c.managed[k] = r
			}
			return nil
		})
		if err != nil {
			return c, err
		}
	}
	for k, r := range c.managed {
		other := c.managed[key{k.Cluster, reverse(k.Target)}]
		if other.Peer.State != r.Peer.State || other.Peer.RunID != r.Peer.RunID {
			return c, fmt.Errorf("%s: missing or conflicting reverse intent", r.Peer.DecisionID)
		}
	}
	return c, nil
}

// Preview compares Git ownership, not the current state of Central.
func Preview(dir, base string, w io.Writer) error {
	before, err := load(base)
	if err != nil {
		return fmt.Errorf("base: %w", err)
	}
	after, err := load(dir)
	if err != nil {
		return err
	}
	if len(after.reports) == 0 {
		return errors.New("no review evidence found; check checkout root")
	}
	for id, h := range before.reports {
		if after.reports[id] != h {
			return fmt.Errorf("prior evidence and decisions must remain immutable: %s", id)
		}
	}
	if base != "" || after.local {
		for l, i := range after.proposed {
			if _, old := before.reports[l.run]; !old && after.managed[i.Key] != i.Record {
				return fmt.Errorf("%s: proposed action missing from desired state", l.decision)
			}
		}
	}
	var lines []string
	for k, r := range after.managed {
		prev, exists := before.managed[k]
		action := "MANAGE"
		if exists {
			action = "KEEP"
			if prev != r {
				action = "UPDATE from " + prev.Peer.State
			}
		}
		lines = append(lines, describe(action, k, r))
	}
	for k, r := range before.managed {
		if _, ok := after.managed[k]; !ok {
			lines = append(lines, describe("RELEASE (no Central change)", k, r))
		}
	}
	slices.Sort(lines)
	fmt.Fprintln(w, "Offline preview against captured evidence only; no Central calls or writes.")
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "Managed peers: %d; reports: %d\n", len(after.managed), len(after.reports))
	return nil
}
func describe(action string, k key, r record) string {
	t := k.Target
	dir := "egress"
	if t.Ingress {
		dir = "ingress"
	}
	state := "desired=" + r.Peer.State
	if strings.HasPrefix(action, "RELEASE") {
		state = "previous=" + r.Peer.State
	}
	return fmt.Sprintf("%s %s/%s/%s %s %s %s:%d captured=%s %s %s %s", action, k.Cluster, r.Namespace, t.DeploymentID, dir, t.Peer.ID, t.Protocol, t.Port, r.Membership, state, r.Peer.RunID, r.Peer.DecisionID)
}
