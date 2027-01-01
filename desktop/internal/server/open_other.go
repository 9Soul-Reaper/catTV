//go:build !windows

package server

import (
	"os/exec"
	"runtime"
)

// openSystemURL launches the platform's default browser handler.
func openSystemURL(u string) {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	_ = exec.Command(name, u).Start()
}
