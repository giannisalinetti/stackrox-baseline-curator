package review

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/central"
)

var ErrPartial = errors.New("partial collection: review coverage in analysis.md")

func Load(input string) (Evidence, error) {
	data, err := os.ReadFile(input)
	if err != nil {
		return Evidence{}, err
	}
	var r central.Report
	if json.Unmarshal(data, &r) != nil {
		return Evidence{}, errors.New("invalid collector JSON")
	}
	return Build(r)
}

// Bundle is the entire publication allowlist. Never walk the output directory.
type Bundle struct {
	Analysis, Evidence, Proposal []byte
}

func (e Evidence) Render(markdown []byte, investigation any) (Bundle, error) {
	return e.RenderProposal(markdown, investigation, e.Draft())
}
func (e Evidence) RenderProposal(markdown []byte, investigation any, p Proposal) (Bundle, error) {
	bundle := struct {
		Evidence
		Investigation any `json:"investigation,omitempty"`
	}{e, investigation}
	evidence, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return Bundle{}, err
	}
	proposal, err := p.YAML()
	if err != nil {
		return Bundle{}, err
	}
	return Bundle{markdown, append(evidence, '\n'), proposal}, nil
}

func (b Bundle) Write(out string) error {
	if err := os.Mkdir(out, 0700); err != nil {
		return err
	}
	for name, content := range map[string][]byte{"analysis.md": b.Analysis, "recommendations.yaml": b.Proposal, "evidence.json": b.Evidence} {
		if err := os.WriteFile(filepath.Join(out, name), content, 0600); err != nil {
			return err
		}
	}
	return nil
}

func (e Evidence) Write(out string, markdown []byte, investigation any) error {
	b, err := e.Render(markdown, investigation)
	if err != nil {
		return err
	}
	if err = b.Write(out); err != nil {
		return err
	}
	if !e.Complete {
		return ErrPartial
	}
	return nil
}
