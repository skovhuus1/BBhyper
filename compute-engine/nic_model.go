package compute

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type VMNICModel string

const (
	NICVirtIO        VMNICModel = "virtio-net-pci"
	NICE1000         VMNICModel = "e1000"
	NICE1000E        VMNICModel = "e1000e"
	NICRTL8139       VMNICModel = "rtl8139"
	NICModelExitCode            = 80
)

var ErrVMNICModelUnavailable = errors.New("the virtual NIC model is unavailable on the VM host")
var vmNICModels = [...]VMNICModel{NICVirtIO, NICE1000, NICE1000E, NICRTL8139}

func (model VMNICModel) Effective() VMNICModel {
	if model == "" {
		return NICVirtIO
	}
	return model
}

func (model VMNICModel) Valid() bool {
	return slices.Contains(vmNICModels[:], model.Effective())
}

func AvailableVMNICModels(ctx context.Context) []VMNICModel {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, QEMU, "-device", "help").CombinedOutput()
	if err != nil {
		return nil
	}
	found := make(map[VMNICModel]bool, len(vmNICModels))
	for line := range strings.SplitSeq(string(output), "\n") {
		fields, ok := strings.CutPrefix(strings.TrimSpace(line), `name "`)
		if !ok {
			continue
		}
		name, _, ok := strings.Cut(fields, `"`)
		if model := VMNICModel(name); ok && name != "" && model.Valid() {
			found[model] = true
		}
	}
	var result []VMNICModel
	for _, model := range vmNICModels {
		if found[model] {
			result = append(result, model)
		}
	}
	return result
}

func (model VMNICModel) Supported(ctx context.Context) bool {
	return slices.Contains(AvailableVMNICModels(ctx), model.Effective())
}
