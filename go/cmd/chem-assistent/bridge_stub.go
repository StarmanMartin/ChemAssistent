package main

import (
	"fmt"
	"os"
)

// runMCPBridge is the `chem-assistent mcp-bridge` subcommand (the MCP server the CLI agents start).
// Round 2 worker A writes the real one in bridge.go: DELETE THIS FILE when bridge.go is merged
// (both define runMCPBridge). Until then the subcommand says so.
func runMCPBridge(args []string) int {
	fmt.Fprintln(os.Stderr, "chem-assistent mcp-bridge: not available in this build (bridge.go missing)")
	return 2
}
