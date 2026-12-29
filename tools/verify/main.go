// Command verify is for maintainers. It never enables interception.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"vetra/internal/core"
	"vetra/internal/netcheck"
	"vetra/internal/packet"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "direct" {
		r := netcheck.Run(context.Background(), core.ProbeOptions{})
		r.Direct = true
		json.NewEncoder(os.Stdout).Encode(r)
		return
	}
	exe := ""
	if len(os.Args) == 2 {
		exe = os.Args[1]
	}
	if err := packet.Selfcheck(exe, true); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
