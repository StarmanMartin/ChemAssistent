// keyring-demo: write / read / readall / delete / lock against the Secret
// Service (or the Credential Manager). It touches the real keyring unless run
// inside keyring/run-private.sh, so it refuses to run without
// CHEMASSISTENT_PRIVATE_BUS=1 (set by that script) on Linux.
package main

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"chemassistent-spike/backends/keyring"
)

func main() {
	if runtime.GOOS == "linux" && os.Getenv("CHEMASSISTENT_PRIVATE_BUS") != "1" {
		fmt.Fprintln(os.Stderr, "refusing to touch a keyring: run through keyring/run-private.sh demo")
		os.Exit(2)
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: keyring-demo write <key> <value> | read <key> | readall <key>... | delete <key> | lock | open")
		os.Exit(2)
	}
	t0 := time.Now()
	store, err := keyring.OpenStore()
	if err != nil {
		fmt.Println("open failed:", err)
		os.Exit(1)
	}
	defer store.Close()
	fmt.Printf("opened in %v\n", time.Since(t0).Round(time.Millisecond))
	args := os.Args[2:]
	switch os.Args[1] {
	case "open":
	case "write":
		check(store.Write(args[0], args[1], "ChemAssistent "+args[0]))
		fmt.Println("written", args[0])
	case "read":
		v, err := store.Read(args[0])
		check(err)
		fmt.Printf("read %s = %q\n", args[0], v)
	case "readall":
		all, err := store.ReadAll(args)
		check(err)
		var keys []string
		for k := range all {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("%s = %q\n", k, all[k])
		}
		fmt.Printf("%d of %s found\n", len(all), strings.Join(args, ","))
	case "delete":
		check(store.Delete(args[0]))
		fmt.Println("deleted", args[0])
	case "lock":
		ss, ok := store.(interface{ Lock() error })
		if !ok {
			fmt.Println("lock: Secret Service only")
			return
		}
		check(ss.Lock())
		fmt.Println("default keyring locked")
	default:
		fmt.Fprintln(os.Stderr, "unknown command")
		os.Exit(2)
	}
}

func check(err error) {
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
}
