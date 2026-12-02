package media

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const AlpineISOSigner = "0482D84022F52DF1C4E7CD43293ACD0907D9495A"

//go:embed trust/alpine.gpg
var alpineISOKeyring []byte

// PublisherSignature carries the detached signature of an ISO that must be verified by the host.
type PublisherSignature struct {
	Fingerprint string `json:"fingerprint"`
	OpenPGP     []byte `json:"openpgp"`
}

func (s PublisherSignature) Valid() bool {
	if s.Fingerprint != AlpineISOSigner || len(s.OpenPGP) > 4096 {
		return false
	}
	armor := bytes.TrimSpace(s.OpenPGP)
	return bytes.HasPrefix(armor, []byte("-----BEGIN PGP SIGNATURE-----")) &&
		bytes.HasSuffix(armor, []byte("-----END PGP SIGNATURE-----"))
}

func (s PublisherSignature) verify(ctx context.Context, image *os.File) error {
	if !s.Valid() {
		return Error{Code: "iso_signature"}
	}
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		return Error{Code: "iso_signature_unavailable"}
	}
	dir, err := os.MkdirTemp("", "bbhyper-iso-signature-")
	if err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "publisher.gpg"), alpineISOKeyring, 0600); err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	if err := os.WriteFile(filepath.Join(dir, "media.sig"), s.OpenPGP, 0600); err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	if _, err := image.Seek(0, io.SeekStart); err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	cmd := exec.CommandContext(ctx, gpgv, "--status-fd", "1", "--homedir", ".", "--keyring", "./publisher.gpg", "media.sig", "-")
	cmd.Dir, cmd.Stdin = dir, image
	status, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return Error{Code: "iso_signature"}
	}
	scanner := bufio.NewScanner(bytes.NewReader(status))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 3 && fields[0] == "[GNUPG:]" && fields[1] == "VALIDSIG" && fields[2] == s.Fingerprint {
			return nil
		}
	}
	return Error{Code: "iso_signature"}
}
