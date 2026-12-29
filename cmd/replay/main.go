// Command replay renders a private collector snapshot without network access.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/central"
	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: replay SNAPSHOT.json NEW_DIRECTORY")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(input, out string) error {
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	var r central.Report
	if err = json.Unmarshal(data, &r); err != nil {
		return errors.New("invalid collector JSON")
	}
	e, err := review.Build(r)
	if err != nil {
		return err
	}
	evidence, err := json.MarshalIndent(e, "", "  ")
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
	for name, content := range map[string][]byte{"analysis.md": e.Markdown(), "recommendations.yaml": proposal, "evidence.json": append(evidence, '\n')} {
		if err = os.WriteFile(filepath.Join(out, name), content, 0600); err != nil {
			return err
		}
	}
	if !e.Complete {
		return errors.New("partial collection: review coverage in analysis.md")
	}
	return nil
}
