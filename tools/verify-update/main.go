// Command verify-update checks the signed application ZIP offline against
// the channel key pinned in the checked-out source.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"vetra/internal/core"
	"vetra/internal/update"
)

func main() {
	prefix := filepath.Join("build", "Vetra-"+core.Version)
	raw, e := os.ReadFile(prefix + "-update.json")
	data, e2 := os.ReadFile(prefix + "-macOS-universal.zip")
	if e != nil || e2 != nil || update.Verify(core.Version, raw, data) != nil {
		fmt.Fprintln(os.Stderr, "Missing release files or invalid signature, version, size or digest.")
		os.Exit(1)
	}
	fmt.Println("OK signed Vetra", core.Version, "universal ZIP,", len(data), "bytes")
}
