//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "nexora-gui is supported on Windows in V1.0")
	os.Exit(1)
}
