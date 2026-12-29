package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplay(t *testing.T) {
	for _, name := range []string{"complete", "partial"} {
		input := "../../internal/review/testdata/" + name + ".json"
		out := filepath.Join(t.TempDir(), name)
		if err := run(input, out); (err != nil) != (name == "partial") {
			t.Fatalf("%s: %v", name, err)
		}
		for _, file := range []string{"analysis.md", "evidence.json", "recommendations.yaml"} {
			info, err := os.Stat(filepath.Join(out, file))
			if err != nil || info.Size() == 0 || info.Mode().Perm()&0077 != 0 {
				t.Fatal(file, err)
			}
		}
		if err := run(input, out); !os.IsExist(err) {
			t.Fatal("expected overwrite protection", err)
		}
	}
}
