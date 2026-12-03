//go:build linux

package update

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const quorumDebianPackage = "etcd-server"

// ReadQuorumRuntime extracts a verified executable from the approved offline bundle.
func ReadQuorumRuntime(ctx context.Context, bundle, manifestID string) ([]byte, error) {
	if os.Geteuid() != 0 || !ValidID(manifestID) {
		return nil, errors.New("quorum runtime import requires root and an approved dependency manifest identifier")
	}
	system, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	defer system.Close()
	keys, err := loadBootUpdateTrust(system)
	if err != nil {
		return nil, err
	}
	return quorumRuntimeFromDependencies(ctx, bundle, manifestID, keys)
}

func quorumRuntimeFromDependencies(ctx context.Context, bundle, manifestID string, keys []ed25519.PublicKey) ([]byte, error) {
	source, err := os.OpenRoot(bundle)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	manifest, _, err := VerifyDependencies(source, keys, manifestID)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(manifest.Packages, []string{quorumDebianPackage}) {
		return nil, errors.New("the approved dependency bundle must use the dedicated etcd-server profile")
	}
	path, err := os.MkdirTemp("/var/tmp", "bbhyper-quorum-dependency-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(path)
	verified, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer verified.Close()
	if err := SnapshotDependencies(ctx, source, verified, manifest); err != nil {
		return nil, err
	}
	var selected string
	for _, archive := range manifest.Archives {
		local := filepath.Join(path, archive.Name)
		data, err := dpkgQuorum(ctx, "--field", local, "Package").Output()
		if err != nil {
			return nil, fmt.Errorf("read Debian dependency identity: %w", err)
		}
		if strings.TrimSpace(string(data)) == quorumDebianPackage {
			if selected != "" {
				return nil, errors.New("the approved dependency bundle contains multiple etcd-server archives")
			}
			selected = local
		}
	}
	if selected == "" {
		return nil, errors.New("the signed etcd-server archive could not be located")
	}
	architecture, err := dpkgQuorum(ctx, "--field", selected, "Architecture").Output()
	if err != nil || strings.TrimSpace(string(architecture)) != "amd64" {
		return nil, errors.New("the approved etcd-server archive is not for amd64")
	}
	return extractEtcdExecutable(ctx, selected)
}

func dpkgQuorum(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/bin/dpkg-deb", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	return cmd
}

func extractEtcdExecutable(ctx context.Context, archive string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := dpkgQuorum(ctx, "--fsys-tarfile", archive)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	data, readErr := readEtcdFromTar(tar.NewReader(pipe))
	if readErr == nil {
		_, readErr = io.Copy(io.Discard, pipe)
	}
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	if err := errors.Join(readErr, cmd.Wait()); err != nil {
		return nil, fmt.Errorf("extract the approved etcd executable: %w", err)
	}
	binary, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("verify etcd executable: %w", err)
	}
	defer binary.Close()
	if binary.Class != elf.ELFCLASS64 || binary.Machine != elf.EM_X86_64 ||
		(binary.Type != elf.ET_EXEC && binary.Type != elf.ET_DYN) || binary.Entry == 0 {
		return nil, errors.New("the archive's etcd executable has an invalid ELF identity")
	}
	return data, nil
}

func readEtcdFromTar(reader *tar.Reader) ([]byte, error) {
	var executable []byte
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if strings.TrimPrefix(header.Name, "./") != "usr/bin/etcd" {
			continue
		}
		if executable != nil || header.Typeflag != tar.TypeReg || header.Mode&0111 == 0 || header.Size <= 0 || header.Size > 96<<20 {
			return nil, errors.New("the Debian archive has an invalid etcd executable member")
		}
		executable, err = io.ReadAll(reader)
		if err != nil || int64(len(executable)) != header.Size {
			return nil, errors.New("the etcd executable is incomplete")
		}
	}
	if executable == nil {
		return nil, errors.New("the Debian archive omits usr/bin/etcd")
	}
	return executable, nil
}
