//go:build windows

package config

import "os"

func inodeOf(os.FileInfo) uint64 { return 0 }
