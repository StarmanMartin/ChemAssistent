package mcp

import "github.com/StarmanMartin/ChemAssistent/go/internal/progs"

// FindCommand is progs.Find (cli_agent.find_command): kept under this name
// for callers of the MCP package; the lookup itself lives in progs.
func FindCommand(command string) string { return progs.Find(command) }

// findProgram is FindCommand, or the command itself when unknown (the start
// then fails with the system's message).
func findProgram(command string) string { return progs.FindOrSelf(command) }
