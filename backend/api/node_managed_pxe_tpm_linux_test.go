package api

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-tpm/tpm2/transport"
	"github.com/google/go-tpm/tpm2/transport/linuxudstpm"
)

func TestManagedJoinTPMBindsAndConsumesApproval(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_SWTPM") != "1" {
		t.Skip("requires explicit opt-in to a software TPM")
	}
	if os.Getenv("BBHYPER_TEST_BMC_DB") == "" {
		t.Fatal("provide a disposable PostgreSQL database for the TPM registration test")
	}
	testManagedJoin(t, true, openTestTPM(t), openTestTPM(t))
}

func openTestTPM(t *testing.T) transport.TPM {
	t.Helper()
	dir := t.TempDir()
	socket := filepath.Join(dir, "tpm.sock")
	command := exec.CommandContext(t.Context(), "swtpm", "socket", "--tpm2",
		"--tpmstate", "dir="+dir, "--server", "type=unixio,path="+socket,
		"--ctrl", "type=unixio,path="+filepath.Join(dir, "control.sock"), "--flags", "not-need-init,startup-clear")
	var log bytes.Buffer
	command.Stdout = &log
	command.Stderr = &log
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
		if t.Failed() && log.Len() > 0 {
			t.Log(log.String())
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tpm, err := linuxudstpm.Open(socket)
		if err == nil {
			t.Cleanup(func() { _ = tpm.Close() })
			return tpm
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("software TPM socket never became available")
	return nil
}
