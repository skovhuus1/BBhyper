//go:build linux

package cluster

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type enrollmentMode uint8

const (
	replaceEnrollment enrollmentMode = iota
	preserveEnrollment
	preserveMatchingEnrollment
)

// InstallOwnershipEnrollment publishes one verified credential generation. A
// reader cannot combine files from the previous and replacement directories.
func InstallOwnershipEnrollment(ctx context.Context, parent, localNodeID string, request OwnershipEnrollment) error {
	return installOwnershipEnrollment(ctx, parent, localNodeID, request, replaceEnrollment)
}

func installOwnershipEnrollment(ctx context.Context, parent, localNodeID string, request OwnershipEnrollment, mode enrollmentMode) error {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(localNodeID) || request.NodeID != localNodeID {
		return ErrOwnershipConfiguration
	}
	config, err := enrollmentConnection(request)
	if err != nil {
		return err
	}
	pinned, err := openEnrollmentParent(parent)
	if err != nil {
		return err
	}
	defer unix.Close(pinned)
	lock, err := unix.Openat(pinned, ".ownership-enrollment.lock", unix.O_RDWR|unix.O_CREAT|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(lock)
	var info unix.Stat_t
	if err := unix.Fstat(lock, &info); err != nil || info.Uid != 0 || info.Mode != unix.S_IFREG|0600 {
		return ErrOwnershipConfiguration
	}
	if err := unix.Flock(lock, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	existing, err := inspectEnrollment(parent, request)
	if err != nil {
		return err
	}
	if existing && mode != replaceEnrollment {
		current, err := readHostOwnership(filepath.Join(parent, "ownership"), request.ClusterID)
		if err != nil {
			return err
		}
		identity, err := x509.ParseCertificate(current.ClientCert.Certificate[0])
		if err != nil || identity.Subject.CommonName != localNodeID {
			return ErrOwnershipConfiguration
		}
		if mode == preserveMatchingEnrollment && !bytes.Equal(identity.Raw, config.ClientCert.Certificate[0]) {
			return ErrOwnershipConfiguration
		}
		config = current
	}
	_, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return err
	}
	_ = closeStore()
	if existing && mode != replaceEnrollment {
		return nil
	}
	return publishEnrollment(pinned, parent, request, existing)
}

func enrollmentConnection(request OwnershipEnrollment) (OwnershipConnection, error) {
	if !uuidPattern.MatchString(request.ClusterID) || request.EtcdCluster == 0 ||
		len(request.Endpoints) == 0 ||
		len(request.Certificates) == 0 || len(request.Certificates) > 64<<10 ||
		len(request.Client) == 0 || len(request.Client) > 64<<10 || len(request.ClientKey) == 0 || len(request.ClientKey) > 64<<10 {
		return OwnershipConnection{}, ErrOwnershipConfiguration
	}
	trust := x509.NewCertPool()
	cert, err := tls.X509KeyPair(request.Client, request.ClientKey)
	if err != nil || !trust.AppendCertsFromPEM(request.Certificates) {
		return OwnershipConnection{}, ErrOwnershipConfiguration
	}
	cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
	if err != nil || cert.Leaf.Subject.CommonName != request.NodeID {
		return OwnershipConnection{}, ErrOwnershipConfiguration
	}
	intermediates := x509.NewCertPool()
	for _, raw := range cert.Certificate[1:] {
		parsed, err := x509.ParseCertificate(raw)
		if err != nil {
			return OwnershipConnection{}, ErrOwnershipConfiguration
		}
		intermediates.AddCert(parsed)
	}
	if _, err := cert.Leaf.Verify(x509.VerifyOptions{Roots: trust, Intermediates: intermediates,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return OwnershipConnection{}, ErrOwnershipConfiguration
	}
	return OwnershipConnection{Endpoints: request.Endpoints, ClusterID: request.EtcdCluster, Trust: trust, ClientCert: cert}, nil
}

func openEnrollmentParent(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Uid != 0 || info.Mode&0022 != 0 {
		_ = unix.Close(fd)
		return -1, ErrOwnershipConfiguration
	}
	return fd, nil
}

func inspectEnrollment(parent string, request OwnershipEnrollment) (bool, error) {
	dir := filepath.Join(parent, "ownership")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(entries) != 4 {
		return false, ErrOwnershipConfiguration
	}
	current, err := readHostOwnership(dir, request.ClusterID)
	if err != nil {
		return false, err
	}
	if current.ClusterID != request.EtcdCluster {
		return false, ErrConsensusIdentity
	}
	return true, nil
}

func publishEnrollment(parentFD int, parent string, request OwnershipEnrollment, existing bool) error {
	payload, err := json.Marshal(hostOwnershipConfig{
		ClusterID: request.ClusterID, EtcdClusterID: request.EtcdCluster, Endpoints: request.Endpoints,
	})
	if err != nil || len(payload) > 8<<10 {
		return ErrOwnershipConfiguration
	}
	staging, err := os.MkdirTemp(parent, ".ownership-")
	if err != nil {
		return err
	}
	contents := map[string][]byte{
		"quorum.json": payload, "ca.pem": request.Certificates, "client.pem": request.Client, "client-key.pem": request.ClientKey,
	}
	defer func() {
		for name := range contents {
			_ = os.Remove(filepath.Join(staging, name))
		}
		_ = os.Remove(staging)
	}()
	for name, data := range contents {
		file, err := os.OpenFile(filepath.Join(staging, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, writeErr := file.Write(data)
		if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
			return err
		}
	}
	stagedDir, err := os.Open(staging)
	if err != nil {
		return err
	}
	if err := errors.Join(stagedDir.Sync(), stagedDir.Close()); err != nil {
		return err
	}
	var flags uint = unix.RENAME_NOREPLACE
	if existing {
		flags = unix.RENAME_EXCHANGE
	}
	if err := unix.Renameat2(parentFD, filepath.Base(staging), parentFD, "ownership", flags); err != nil {
		return err
	}
	return unix.Fsync(parentFD)
}
