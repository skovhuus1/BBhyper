package compute

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
	"time"
)

const MaxVMStartDelaySeconds = 3600

type VMStartPolicy struct {
	Autostart    bool   `json:"autostart"`
	DelaySeconds uint16 `json:"delaySeconds"`
}

func (policy VMStartPolicy) Valid() bool {
	return policy.DelaySeconds <= MaxVMStartDelaySeconds
}

func VMAutostartEnabled(ctx context.Context) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, "/usr/bin/systemctl", "show", "--property=ExecStartPost", "--value", "bbh-agent.service").Output()
	return err == nil && bytes.Contains(output, []byte("/usr/lib/bbhyper/bbhyper-compute vm-autostart "))
}
