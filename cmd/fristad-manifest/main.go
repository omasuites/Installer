// Command fristad-manifest writes manifest.json for a directory of OCI
// archives named <variant>-<channel>.oci.tar, checking each against its
// pinned digest. Used by iso/build-iso.sh.
//
//	fristad-manifest DIR variant:channel=repo@sha256:... [...]
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/omasuites/installer/internal/manifest"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: fristad-manifest DIR variant:channel=repo@sha256:... [...]")
		os.Exit(2)
	}
	dir := os.Args[1]
	var specs []manifest.Spec
	for _, a := range os.Args[2:] {
		s, err := manifest.ParseSpec(a)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fristad-manifest:", err)
			os.Exit(2)
		}
		specs = append(specs, s)
	}
	m, err := manifest.Build(dir, specs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fristad-manifest:", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(out, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "fristad-manifest:", err)
		os.Exit(1)
	}
}
