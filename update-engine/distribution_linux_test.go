package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestManagementActionsApproval(t *testing.T) {
	for _, name := range []string{"python3", "openssl"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name)
		}
	}
	root, key, _ := signedFixture(t, "1.2.0-dev.2", "development")
	signed, err := readSignedUpdate(root, []ed25519.PublicKey{key})
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	path := filepath.Join(work, "fixture.pem")
	if err = os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	header := filepath.Join(work, "approval")
	run := func(notes string) error {
		cmd := exec.Command("python3", "../packaging/send-update.py", root.Name(), header, "--authorize", path)
		cmd.Env = append(os.Environ(), "PUBLIC_NOTES="+notes, "PUBLIC_LIMITATIONS=Ingen")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("authorization test output: %s", output)
		}
		return err
	}
	if err = run("Test æøå"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	_ = binary.Write(&wire, binary.BigEndian, uint32(len(data)))
	wire.Write(data)
	notes, _, err := releaseNotes(&wire, signed.id(), "development", "", []ed25519.PublicKey{pub})
	if err != nil || notes != "Test æøå\n\nIngen" {
		t.Fatal(notes, err)
	}
	if run("https://github.com/example/private") == nil {
		t.Fatal("source link accepted")
	}
}
