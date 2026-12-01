package update

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"testing"
)

func TestRemoteAgentWatchdogUsesApprovedUnit(t *testing.T) {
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
	const id = "082a32fc-b6aa-4f20-9cd4-d9e655d85f5f"
	legacy := []byte("[Service]\nType=simple\n")
	approved := fmt.Sprintf("%x", sha256.Sum256(legacy))
	must(system.WriteFile(localAgentUnitPath, legacy, 0644))
	must(installRemoteWatchdog(t.Context(), system, id, approved))
	if _, err := system.Lstat(dropIn); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy release unexpectedly added a watchdog: %v", err)
	}
	modern := []byte("[Service]\n" + agentWatchdogSettings)
	must(system.WriteFile(localAgentUnitPath, modern, 0644))
	if err := installRemoteWatchdog(t.Context(), system, id, approved); err == nil {
		t.Fatal("an altered agent unit was accepted")
	}
	approved = fmt.Sprintf("%x", sha256.Sum256(modern))
	must(installRemoteWatchdog(t.Context(), system, id, approved))
	must(installRemoteWatchdog(t.Context(), system, id, approved))
	installed, err := system.ReadFile(dropIn)
	must(err)
	if string(installed) != string(modern) {
		t.Fatal("remote watchdog configuration differs from the signed service")
	}
}
