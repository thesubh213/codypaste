//go:build ignore

// checkstatic verifies that a Linux binary is fully static.
//
//	go run scripts/checkstatic.go dist/codypaste_linux_amd64
package main

import (
	"debug/elf"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run scripts/checkstatic.go <linux-binary>")
		os.Exit(2)
	}
	f, err := elf.Open(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
	defer f.Close()

	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			fmt.Fprintln(os.Stderr, "FAIL: binary has an ELF interpreter (dynamically linked)")
			os.Exit(1)
		}
	}
	if libs, err := f.ImportedLibraries(); err == nil && len(libs) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: imports dynamic libraries: %v\n", libs)
		os.Exit(1)
	}
	fmt.Printf("OK: %s is statically linked (%s, %s)\n", os.Args[1], f.Machine, f.Type)
}
