package compute

import (
	"errors"
	"regexp"
	"strconv"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

var systemdInvocationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

var (
	ErrLiveMigrationTransferFailed  = errors.New("QEMU reported a terminal failure for the live migration transfer")
	ErrLiveMigrationDestinationBusy = errors.New("the VM is in use on the destination host")
	ErrLiveMigrationCPUUnsupported  = errors.New("the VM does not expose a supported migratable CPU model")
	ErrLiveMigrationCPUUnavailable  = errors.New("QEMU could not confirm the VM CPU profile")
	ErrLiveMigrationCPUMismatch     = errors.New("the destination cannot reproduce the VM CPU profile")
)

const kvmGuestCPUModel = "qemu64,vmx=off,svm=off"

var migrationMachineType = regexp.MustCompile(`^pc-q35-[0-9]{1,3}\.[0-9]{1,3}(\.[0-9]{1,3})?$`)

// LiveMigrationCPU identifies the realized x86 CPU and its versioned Q35 machine.
type LiveMigrationCPU struct {
	Machine      string `json:"machine"`
	Fingerprint  string `json:"fingerprint"`
	TSCFrequency uint64 `json:"tscFrequency"`
}

func (cpu LiveMigrationCPU) Valid() bool {
	return migrationMachineType.MatchString(cpu.Machine) && ValidMediaDigest(cpu.Fingerprint) &&
		cpu.TSCFrequency >= 1_000_000 && cpu.TSCFrequency <= 100_000_000_000 && cpu.TSCFrequency%1_000 == 0
}

// Versioned CPU evidence is optional when decoding previously persisted jobs.
func (cpu LiveMigrationCPU) validOrLegacy() bool { return cpu == (LiveMigrationCPU{}) || cpu.Valid() }

func (cpu LiveMigrationCPU) qemuOptions() string {
	return kvmGuestCPUModel + ",enforce=on,tsc-frequency=" + strconv.FormatUint(cpu.TSCFrequency, 10)
}

// LiveMigrationVMRequest binds the named migration to one VM definition and
// systemd invocation. The host command determines its role in the handoff.
type LiveMigrationVMRequest struct {
	Handoff            cluster.Handoff     `json:"handoff"`
	DefinitionRevision string              `json:"definitionRevision"`
	Invocation         string              `json:"invocation"`
	CPU                LiveMigrationCPU    `json:"cpu,omitzero"`
	DestinationDisk    storage.VMVolumeRef `json:"destinationDisk,omitzero"`
}

func (input LiveMigrationVMRequest) Valid() bool {
	return (LiveMigrationPreparation{Handoff: input.Handoff, DefinitionRevision: input.DefinitionRevision}).Valid() &&
		systemdInvocationID.MatchString(input.Invocation) && input.Invocation != "00000000000000000000000000000000" &&
		input.CPU.validOrLegacy() && (!input.usesReservedDisk() || input.DestinationDisk.Valid())
}

func (input LiveMigrationVMRequest) usesReservedDisk() bool {
	return input.DestinationDisk != (storage.VMVolumeRef{})
}

// LiveMigrationPreparation identifies the VM and revision before its systemd
// invocation has been confirmed on either host.
type LiveMigrationPreparation struct {
	Handoff            cluster.Handoff `json:"handoff"`
	DefinitionRevision string          `json:"definitionRevision"`
}

func (input LiveMigrationPreparation) Valid() bool {
	return input.Handoff.ValidForLiveMigration() && ValidMediaDigest(input.DefinitionRevision)
}

func (input LiveMigrationPreparation) matchesDefinition(d Definition) bool {
	return input.Valid() && d.Clustered() && d.Ownership == input.Handoff.Previous && d.Revision() == input.DefinitionRevision
}

// LiveMigrationSource describes the running source observed by the owning host.
type LiveMigrationSource struct {
	Request          LiveMigrationVMRequest `json:"request"`
	Definition       Definition             `json:"definition"`
	CPU              LiveMigrationCPU       `json:"cpu,omitzero"`
	GuestUplinkSlots uint16                 `json:"guestUplinkSlots,omitempty"`
}

func (source LiveMigrationSource) ValidFor(input LiveMigrationPreparation) bool {
	return source.Request.Valid() && source.Request.Handoff == input.Handoff &&
		source.Request.DefinitionRevision == input.DefinitionRevision && !source.Request.usesReservedDisk() &&
		source.CPU.validOrLegacy() && source.Definition.Validate() == nil && input.matchesDefinition(source.Definition) &&
		source.Definition.validGuestUplinkSlots(source.GuestUplinkSlots)
}

// LiveMigrationTarget is the exact definition staged on the receiving host.
type LiveMigrationTarget struct {
	Preparation      LiveMigrationPreparation     `json:"preparation"`
	Definition       Definition                   `json:"definition"`
	CPU              LiveMigrationCPU             `json:"cpu,omitzero"`
	Disk             LiveMigrationDiskReservation `json:"disk,omitzero"`
	GuestUplinkSlots uint16                       `json:"guestUplinkSlots,omitempty"`
}

func (target LiveMigrationTarget) Valid() bool {
	return target.CPU.validOrLegacy() && target.Definition.Validate() == nil && target.Preparation.matchesDefinition(target.Definition) &&
		target.Definition.validGuestUplinkSlots(target.GuestUplinkSlots) &&
		(target.Disk == (LiveMigrationDiskReservation{}) || (target.CPU.Valid() && target.Disk.matchesTarget(target)))
}

func (vm Definition) validGuestUplinkSlots(slots uint16) bool {
	if slots == 0 {
		return true
	}
	for _, adapter := range vm.NetworkAdapters() {
		if adapter.VLAN > 1 {
			slots &^= uint16(1) << adapter.Slot
		}
	}
	return slots == 0
}

// LiveMigrationActivation records a confirmed destination activation. The
// receipt belongs to the job and remains available after a later shutdown.
type LiveMigrationActivation struct {
	HandoffID  string        `json:"handoffId"`
	Invocation string        `json:"invocation"`
	Ownership  cluster.Claim `json:"ownership"`
	Revision   string        `json:"revision"`
}

func (result LiveMigrationActivation) ValidFor(input LiveMigrationVMRequest) bool {
	move := input.Handoff
	return input.Valid() && result.HandoffID == move.ID && result.Invocation == input.Invocation &&
		result.Ownership.VM == move.Previous.VM && result.Ownership.Owner == move.Destination &&
		result.Ownership.Generation == move.Previous.Generation+1 && ValidMediaDigest(result.Revision)
}
