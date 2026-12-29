// Package desired handles Git documents only. No Central client or model is needed.
package desired

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
	"gopkg.in/yaml.v3"
)

type Metadata struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}
type Peer struct {
	Peer       review.Peer `json:"peer"`
	Ingress    bool        `json:"ingress"`
	Port       uint16      `json:"port"`
	Protocol   string      `json:"protocol"`
	State      string      `json:"state"`
	RunID      string      `json:"runId"`
	DecisionID string      `json:"decisionId"`
}
type Spec struct {
	ClusterID    string `json:"clusterId"`
	DeploymentID string `json:"deploymentId"`
	Peers        []Peer `json:"peers"`
}
type Manifest struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
}

func (m Manifest) Path() string {
	return "clusters/" + m.Spec.ClusterID + "/" + m.Metadata.Namespace + "/" + m.Spec.DeploymentID + ".yaml"
}
func (p Peer) target(id string) review.Target {
	return review.Target{DeploymentID: id, Peer: p.Peer, Ingress: p.Ingress, Port: p.Port, Protocol: p.Protocol}
}

var component = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)

func safe(parts ...string) bool {
	for _, s := range parts {
		if !component.MatchString(s) || strings.Contains(s, "..") || strings.HasSuffix(s, ".") {
			return false
		}
	}
	return true
}
func (m Manifest) Validate(path string) error {
	s := m.Spec
	if m.APIVersion != review.Version || m.Kind != "NetworkBaseline" || !safe(s.ClusterID, m.Metadata.Namespace, m.Metadata.Name, s.DeploymentID) || path != m.Path() || len(s.Peers) == 0 {
		return fmt.Errorf("invalid manifest identity or empty peers: %s", path)
	}
	seen := map[review.Target]bool{}
	for _, p := range s.Peers {
		t := p.target(s.DeploymentID)
		if !supported(t) || !safe(p.RunID, p.DecisionID) || seen[t] || (p.State != "trusted" && p.State != "untrusted") {
			return fmt.Errorf("invalid or duplicate managed peer in %s", path)
		}
		seen[t] = true
	}
	return nil
}
func supported(t review.Target) bool {
	return safe(t.DeploymentID, t.Peer.ID) && t.Peer.Type == "DEPLOYMENT" && t.Port > 0 && (t.Protocol == "L4_PROTOCOL_TCP" || t.Protocol == "L4_PROTOCOL_UDP")
}

// Reject aliases, merge keys, duplicate keys and non-JSON scalar types before
// decoding. A round trip catches missing, misspelled and case-folded fields.
func decode(data []byte, out any) error {
	d := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := d.Decode(&doc); err != nil {
		return err
	}
	if d.Decode(new(yaml.Node)) != io.EOF {
		return errors.New("expected one YAML document")
	}
	if err := checkNode(&doc); err != nil {
		return err
	}
	var raw any
	if err := doc.Decode(&raw); err != nil {
		return err
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, out); err != nil {
		return err
	}
	typed, err := json.Marshal(out)
	if err != nil {
		return err
	}
	var normalized any
	if err = json.Unmarshal(typed, &normalized); err != nil {
		return err
	}
	canonical, _ := json.Marshal(normalized)
	if !bytes.Equal(b, canonical) {
		return errors.New("unexpected, missing or noncanonical field")
	}
	return nil
}
func checkNode(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0 {
		return errors.New("aliases, anchors and explicit tags not allowed")
	}
	if n.Tag == "!!timestamp" {
		n.Tag = "!!str"
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && c.Tag != "!!str" {
			return errors.New("expected string key")
		}
		if err := checkNode(c); err != nil {
			return err
		}
	}
	return nil
}
func Parse(path string, data []byte) (Manifest, error) {
	var m Manifest
	if err := decode(data, &m); err != nil {
		return m, err
	}
	return m, m.Validate(path)
}
func (m Manifest) YAML() ([]byte, error) {
	if err := m.Validate(m.Path()); err != nil {
		return nil, err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err = json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	return yaml.Marshal(obj)
}

// Merge only explicitly proposed tuples. Unrelated approved peers survive.
func Merge(base, patch Manifest) (Manifest, error) {
	if base.Path() != patch.Path() {
		return Manifest{}, errors.New("manifest scope mismatch")
	}
	out := base
	out.Spec.Peers = slices.Clone(base.Spec.Peers)
	for _, p := range patch.Spec.Peers {
		i := slices.IndexFunc(out.Spec.Peers, func(q Peer) bool { return q.target("") == p.target("") })
		if i < 0 {
			out.Spec.Peers = append(out.Spec.Peers, p)
		} else {
			out.Spec.Peers[i] = p
		}
	}
	return out, out.Validate(base.Path())
}
