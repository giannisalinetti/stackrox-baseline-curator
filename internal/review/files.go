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

func (e Evidence) Write(out string, markdown []byte, investigation any) error {
	bundle := struct {
		Evidence
		Investigation any `json:"investigation,omitempty"`
	}{e, investigation}
	evidence, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	proposal, err := e.Draft().YAML()
	if err != nil {
		return err
	}
	if err = os.Mkdir(out, 0700); err != nil {
		return err
	}
	for name, content := range map[string][]byte{"analysis.md": markdown, "recommendations.yaml": proposal, "evidence.json": append(evidence, '\n')} {
		if err = os.WriteFile(filepath.Join(out, name), content, 0600); err != nil {
			return err
		}
	}
	if !e.Complete {
		return ErrPartial
	}
	return nil
}
