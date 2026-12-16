package network

import (
	"context"
	_ "embed"
	"os"
	"os/exec"
	"syscall"
)

//go:embed fabric.py
var fabric string

func RunFabric(ctx context.Context, path string) error {
	c := exec.CommandContext(ctx, "/usr/bin/python3", "-I", "-c", fabric, path)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	return c.Run()
}
