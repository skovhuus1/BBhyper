//go:build linux

package update

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"virtualization-platform/cluster-engine"
)

const guestRestartState = "var/lib/bbhyper/update-transactions/.guest-restart.json"
const guestRestartNodeID = "etc/bbhyper-agent/agent-id"
const guestRestartHeartbeatUnit = "etc/systemd/system/multi-user.target.wants/bbh-ha-heartbeat.service"

type guestRestartJournal struct {
	Pending   *GuestRestartWitness `json:"pending,omitempty"`
	Confirmed *GuestRestartWitness `json:"confirmed,omitempty"`
}

// ObserveGuestRestart reports evidence local to this installed agent and
// current Linux boot. A pending observation is pinned before publication.
func ObserveGuestRestart(nodeID string) (*GuestRestartWitness, error) {
	boot, err := currentBootID()
	if err != nil {
		return nil, err
	}
	system, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	defer system.Close()
	journal, err := readGuestRestart(system)
	if err != nil || !journal.needsConfirmation(nodeID, boot) {
		return journal.forBoot(nodeID, boot), err
	}
	lock, err := lockNodeRoot(system, false)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	return confirmGuestRestart(system, nodeID, boot)
}

func (j guestRestartJournal) needsConfirmation(nodeID, boot string) bool {
	return j.Pending != nil && j.Pending.NodeID == nodeID && validBootID(boot) && j.Pending.OldBootID != boot
}

func (j guestRestartJournal) forBoot(nodeID, boot string) *GuestRestartWitness {
	if j.Confirmed != nil && j.Confirmed.NodeID == nodeID && j.Confirmed.NewBootID == boot {
		return j.Confirmed
	}
	return nil
}

// Callers hold the reboot transaction lock through the shutdown request.
func recordGuestRestart(system *os.Root, operation, boot, kind string) error {
	guard, err := readMetadata(system, bootRebootGuard, 65)
	if err != nil || string(guard) != operation+"\n" {
		return errors.Join(errors.New("the guest startup guard is missing or changed"), err)
	}
	if err := validateNodeParent(system, guestRestartNodeID, false, false); err != nil {
		return err
	}
	info, err := system.Lstat(guestRestartNodeID)
	if errors.Is(err, os.ErrNotExist) {
		// Local update commands can also run before an agent is enrolled.
		return nil
	}
	if err != nil {
		return err
	}
	uid, _ := nodeOwner(info)
	if !info.Mode().IsRegular() || uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("agent identity must be a protected root file")
	}
	node, err := readMetadata(system, guestRestartNodeID, 65)
	if err != nil {
		return err
	}
	witness := GuestRestartWitness{OperationID: operation, OldBootID: boot, NodeID: strings.TrimSpace(string(node)), Kind: kind}
	if !witness.validSource() {
		return errors.New("invalid guest restart evidence")
	}
	if _, err := confirmGuestRestart(system, witness.NodeID, boot); err != nil {
		return err
	}
	journal, err := readGuestRestart(system)
	if err != nil {
		return err
	}
	if journal.Pending != nil && *journal.Pending == witness {
		return nil
	}
	if (journal.Pending != nil && journal.Pending.OperationID == operation) ||
		(journal.Confirmed != nil && journal.Confirmed.OperationID == operation) {
		return errors.New("the reboot operation is already bound to different restart evidence")
	}
	journal.Pending = &witness
	return saveGuestRestart(system, journal)
}

func protectGuestRestart(ctx context.Context, system *os.Root, operation string) error {
	if _, err := system.Lstat(guestRestartHeartbeatUnit); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	journal, err := readGuestRestart(system)
	if err != nil || journal.Pending == nil || journal.Pending.OperationID != operation {
		return errors.Join(cluster.ErrHostRestartGuard, err)
	}
	node := cluster.NodeBoot{NodeID: journal.Pending.NodeID, BootID: journal.Pending.OldBootID}
	return cluster.ReserveLocalHostRestart(ctx, node, operation)
}

func confirmGuestRestart(system *os.Root, nodeID, boot string) (*GuestRestartWitness, error) {
	journal, err := readGuestRestart(system)
	if err != nil || !journal.needsConfirmation(nodeID, boot) {
		return journal.forBoot(nodeID, boot), err
	}
	pending := journal.Pending
	if pending.Kind == guestRestartDirect {
		restart, err := readHostRestart(system)
		if err != nil || restart == nil || restart.State != "requested" ||
			restart.OperationID != pending.OperationID || restart.BootID != pending.OldBootID {
			return journal.forBoot(nodeID, boot), err
		}
	} else {
		status, err := readBootUpdate(system)
		if err != nil {
			return nil, err
		}
		// system-update boots once to apply the update and then into normal
		// service. Only a completed installation with the trigger cleared is
		// eligible to claim the observation.
		_, trigger, err := bootUpdateTrigger(system)
		if err != nil || trigger || status == nil || status.State != "installed" ||
			status.OperationID != pending.OperationID || status.ScheduledBoot != pending.OldBootID {
			return journal.forBoot(nodeID, boot), err
		}
		target, err := system.Readlink("run/systemd/generator.early/default.target")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if strings.HasSuffix(target, "/system-update.target") {
			return journal.forBoot(nodeID, boot), nil
		}
	}
	pending.NewBootID = boot
	journal.Confirmed, journal.Pending = pending, nil
	if err := saveGuestRestart(system, journal); err != nil {
		return nil, err
	}
	return journal.Confirmed, nil
}

// A rejected restart must revoke its pending evidence while guest startup is
// still blocked. Evidence already pinned to an earlier successor is retained.
func revokeGuestRestart(system *os.Root, operation string) error {
	journal, err := readGuestRestart(system)
	if err != nil || journal.Pending == nil || journal.Pending.OperationID != operation {
		return err
	}
	witness := *journal.Pending
	journal.Pending = nil
	if err := saveGuestRestart(system, journal); err != nil {
		return err
	}
	if _, err := system.Lstat(guestRestartHeartbeatUnit); err == nil {
		// If quorum cannot be reached the lease still expires on its own.
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = cluster.CancelLocalHostRestart(ctx, cluster.NodeBoot{NodeID: witness.NodeID, BootID: witness.OldBootID}, operation)
	}
	return nil
}

func readGuestRestart(system *os.Root) (guestRestartJournal, error) {
	if err := validateNodeParent(system, guestRestartState, false, false); err != nil {
		return guestRestartJournal{}, err
	}
	info, err := system.Lstat(guestRestartState)
	if errors.Is(err, os.ErrNotExist) {
		return guestRestartJournal{}, nil
	}
	if err != nil {
		return guestRestartJournal{}, err
	}
	uid, gid := nodeOwner(info)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || uid != 0 || gid != 0 {
		return guestRestartJournal{}, errors.New("guest restart journal is not a private root file")
	}
	data, err := readMetadata(system, guestRestartState, 2048)
	if err != nil {
		return guestRestartJournal{}, err
	}
	var journal guestRestartJournal
	if json.Unmarshal(data, &journal) != nil ||
		(journal.Pending != nil && (!journal.Pending.validSource() || journal.Pending.NewBootID != "")) ||
		(journal.Confirmed != nil && !journal.Confirmed.Valid()) ||
		(journal.Pending != nil && journal.Confirmed != nil && journal.Pending.OperationID == journal.Confirmed.OperationID) {
		return guestRestartJournal{}, errors.New("invalid guest restart journal")
	}
	return journal, nil
}

func saveGuestRestart(system *os.Root, journal guestRestartJournal) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	return writeOfflineConstant(system, guestRestartState, string(data)+"\n", 0600)
}
