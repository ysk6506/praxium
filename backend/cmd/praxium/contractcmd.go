package main

import (
	"fmt"
	"io"

	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/defkinds"
)

// runContract handles `praxium contract assemble|check`: the same assembly the
// harness repeats to see whether the committed document is current.
func runContract(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "defschemas" {
		data, err := defkinds.Part()
		if err != nil {
			fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
			return exitFailure
		}
		_, _ = stdout.Write(data)
		return exitOK
	}
	if len(args) != 1 || (args[0] != "assemble" && args[0] != "check") {
		fmt.Fprint(stderr, "usage: praxium contract assemble|check|defschemas\n")
		return exitUsage
	}
	data, err := contract.Assemble(contract.Files(), contract.PartsDir)
	if err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return exitFailure
	}
	if args[0] == "assemble" {
		_, _ = stdout.Write(data)
		return exitOK
	}
	if string(data) != string(contract.OpenAPI()) {
		fmt.Fprint(stderr, "praxium: the committed contract is not what the parts assemble to; run `praxium contract assemble`\n")
		return exitFailure
	}
	return exitOK
}
