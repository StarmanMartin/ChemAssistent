//go:build windows

package mcp

import "testing"

func spawnSleeper() int { return -1 }

func alive(pid int) bool { return false }

func waitGone(t *testing.T, pid int, what string) {}
