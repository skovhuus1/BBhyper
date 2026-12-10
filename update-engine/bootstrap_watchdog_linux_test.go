package update

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"testing"
)

func TestRemoteAgentDropInsUseApprovedUnit(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("bootstrap ownership checks require root")
	}
	system, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer system.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(system.MkdirAll(path.Dir(localAgentUnitPath), 0755))
	const dropIn = "etc/systemd/system/" + remoteAgentUnit + ".d/10-bbhyper-watchdog.conf"
	const replicaDropIn = "etc/systemd/system/" + remoteAgentUnit + ".d/20-bbhyper-replica-peer.conf"
	const id = "082a32fc-b6aa-4f20-9cd4-d9e655d85f5f"
	legacy := []byte("[Service]\nType=simple\n")
	approved := fmt.Sprintf("%x", sha256.Sum256(legacy))
	must(system.WriteFile(localAgentUnitPath, legacy, 0644))
	must(installRemoteAgentDropIns(t.Context(), system, id, approved))
	if _, err := system.Lstat(dropIn); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy release unexpectedly added a watchdog: %v", err)
	}
	if _, err := system.Lstat(replicaDropIn); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy release unexpectedly added replica settings: %v", err)
	}
	modern := []byte("[Service]\n" + agentWatchdogSettings)
	must(system.WriteFile(localAgentUnitPath, modern, 0644))
	if err := installRemoteAgentDropIns(t.Context(), system, id, approved); err == nil {
		t.Fatal("an altered agent unit was accepted")
	}
	approved = fmt.Sprintf("%x", sha256.Sum256(modern))
	must(installRemoteAgentDropIns(t.Context(), system, id, approved))
	must(installRemoteAgentDropIns(t.Context(), system, id, approved))
	installed, err := system.ReadFile(dropIn)
	must(err)
	if string(installed) != string(modern) {
		t.Fatal("remote watchdog configuration differs from the signed service")
	}
	must(system.WriteFile("etc/systemd/system/"+remoteAgentUnit, []byte(remoteAgentUnitBody), 0644))
	modern = append(modern, []byte("StateDirectory=bbhyper/update-transactions bbhyper/backup-node\nReadWritePaths=/etc/credstore -/mnt/bbhyper-backup-volumes\n")...)
	must(system.WriteFile(localAgentUnitPath, modern, 0644))
	approved = fmt.Sprintf("%x", sha256.Sum256(modern))
	must(installRemoteAgentDropIns(t.Context(), system, id, approved))
	must(installRemoteAgentDropIns(t.Context(), system, id, approved))
	replica, err := system.ReadFile(replicaDropIn)
	must(err)
	if string(replica) != "[Service]\nStateDirectory=bbhyper/backup-node\nReadWritePaths=-/mnt/bbhyper-backup-volumes\n" {
		t.Fatal("remote replica configuration differs from the signed permissions")
	}
	unit, err := system.ReadFile("etc/systemd/system/" + remoteAgentUnit)
	must(err)
	if string(unit) != remoteAgentUnitBody {
		t.Fatal("remote unit was modified while adding replica settings")
	}
	must(system.WriteFile(replicaDropIn, []byte("[Service]\nReadWritePaths=/\n"), 0644))
	if err := installRemoteAgentDropIns(t.Context(), system, id, approved); err == nil {
		t.Fatal("activation accepted a conflicting replica drop-in")
	}
}
