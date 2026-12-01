//go:build !linux && !windows

package keystore

func openSystem() (Backend, error) { return nil, Errorf("no system keyring on this platform") }
