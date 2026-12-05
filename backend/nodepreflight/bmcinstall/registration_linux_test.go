package bmcinstall

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistrationImageReadByLinuxTools(t *testing.T) {
	mcopy, err := exec.LookPath("mcopy")
	if err != nil {
		t.Skip("requires mtools")
	}
	blkid, err := exec.LookPath("blkid")
	if err != nil {
		t.Skip("requires blkid")
	}
	for _, code := range []string{"https://management.example.test/#bbh1.fixture", strings.Repeat("a", 1200)} {
		image := filepath.Join(t.TempDir(), "registration.img")
		if err := os.WriteFile(image, registrationImage(code), 0600); err != nil {
			t.Fatal(err)
		}
		label, err := exec.CommandContext(t.Context(), blkid, "-p", "-s", "LABEL", "-o", "value", image).Output()
		if err != nil || strings.TrimSpace(string(label)) != "BBHJOIN" {
			t.Fatalf("registration disk signature: %q, %v", label, err)
		}
		contents, err := exec.CommandContext(t.Context(), mcopy, "-i", image, "::BBHJOIN.KEY", "-").Output()
		if err != nil || string(contents) != code {
			t.Fatalf("registration file differs from its test input: %v", err)
		}
	}
}
