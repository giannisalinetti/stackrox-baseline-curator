// Command replay renders a private collector snapshot without network access.
package main

import (
	"fmt"
	"os"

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
	e, err := review.Load(input)
	if err != nil {
		return err
	}
	return e.Write(out, e.Markdown(), nil)
}
