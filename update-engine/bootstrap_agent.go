package update

import (
	"errors"
	"regexp"
	"strings"
)

var bootstrapAgentID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

type BootstrapAgentReceipt struct {
	AgentID     string `json:"agentId"`
	ManifestID  string `json:"manifestId"`
	Version     string `json:"version"`
	Endpoint    string `json:"endpoint"`
	Token       string `json:"token"`
	Certificate string `json:"certificate"`
	Kernel      string `json:"kernel,omitempty"`
	Reboot      bool   `json:"reboot,omitempty"`
}

type BootstrapReboot struct {
	Kernel   string
	Approved bool
}

func ValidBootstrapKernel(kernel string) bool {
	return kernelRelease.MatchString(kernel) && strings.HasSuffix(kernel, "-amd64")
}

var ErrBootstrapRebootApproval = errors.New("kernel activation requires a separately approved restart")
var ErrBootstrapBootloader = errors.New("a safe one-time GRUB boot could not be established")

const BootstrapRebootSignal = "reboot\n"

type BootstrapActivationSignal struct {
	Code string `json:"code"`
}
