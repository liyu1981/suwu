package main

// `suwu hc` — run the managed herdr-core.
//
// Suwu ships (or downloads) a pinned herdr-core, so a machine that has never
// installed `hc` can still run its daemon: `suwu hc server start`, `suwu hc ls`,
// `suwu hc run --bg claude`. Resolution is pkg/herdr's (SUWU_HC_BIN → managed
// ~/.suwu/bin/herdr-core → PATH → embedded archive → pinned download); this
// command only runs it, so argv, exit codes and signals are the tool's own.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"suwu/pkg/herdr"
)

func hcMain(args []string) int {
	bin, err := herdr.Resolve()
	if err != nil {
		fmt.Fprintf(os.Stderr, "suwu hc: %v\n", err)
		return 1
	}
	argv := append([]string{bin.Path}, args...)
	if runtime.GOOS != "windows" {
		if err := syscall.Exec(bin.Path, argv, os.Environ()); err == nil {
			return 0 // unreachable: a successful Exec never returns
		}
		fmt.Fprintf(os.Stderr, "suwu hc: exec %s: %v\n", bin.Path, err)
		return 1
	}
	// Windows: syscall.Exec is a stub that always returns EWINDOWS (plan
	// §3.4), so spawn and wait with inherited stdio instead — argv and
	// exit codes are still the tool's own.
	cmd := exec.Command(bin.Path, args...)
	cmd.Args = argv
	cmd.Env = os.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if runErr := cmd.Run(); runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			return exit.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "suwu hc: %v\n", runErr)
		return 1
	}
	return 0
}
