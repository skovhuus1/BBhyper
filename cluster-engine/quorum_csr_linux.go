//go:build linux

package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	quorumCSRDir      = "/etc/bbhyper/quorum-requests"
	quorumCSRCapacity = 8
	quorumCSRLifetime = 7 * 24 * time.Hour
)

type quorumCSRRecord struct {
	Public  QuorumCertificateRequests `json:"public"`
	Peer    []byte                    `json:"peerKey"`
	Server  []byte                    `json:"serverKey"`
	Observe []byte                    `json:"observerKey"`
	Expires time.Time                 `json:"expires"`
}

func (r *quorumCSRRecord) clear() {
	clear(r.Peer)
	clear(r.Server)
	clear(r.Observe)
}

type quorumKeyBinding struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

func RequestQuorumCertificates(ctx context.Context, request QuorumKeyRequest) (QuorumCertificateRequests, error) {
	return runQuorumCertificateRequests(ctx, "/usr/lib/bbhyper/bbhyper-compute", request)
}

func runQuorumCertificateRequests(ctx context.Context, compute string, request QuorumKeyRequest) (QuorumCertificateRequests, error) {
	var result QuorumCertificateRequests
	if !request.Valid() {
		return result, ErrQuorumNodeConfiguration
	}
	if err := runQuorumHelper(ctx, compute, "request-certificates", request, &result, MaxQuorumCSR); err != nil {
		return QuorumCertificateRequests{}, err
	}
	if !result.ValidFor(request) {
		return QuorumCertificateRequests{}, errQuorumProvisionReceipt
	}
	return result, nil
}

func GenerateQuorumRequests(_ context.Context, nodeID string, request QuorumKeyRequest) (QuorumCertificateRequests, error) {
	if os.Geteuid() != 0 || !request.Valid() || request.NodeID != nodeID {
		return QuorumCertificateRequests{}, ErrQuorumNodeConfiguration
	}
	dir, closeDir, err := lockedQuorumCSR(true)
	if err != nil {
		return QuorumCertificateRequests{}, err
	}
	defer closeDir()
	now := time.Now().UTC()
	file := request.ID + ".json"
	record, err := readQuorumCSRRecord(dir, file)
	if err == nil {
		defer record.clear()
		if !record.Public.ValidFor(request) || !now.Before(record.Expires) {
			return QuorumCertificateRequests{}, ErrQuorumNodeConfiguration
		}
		return record.Public, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return QuorumCertificateRequests{}, err
	}
	if err := pruneQuorumCSR(dir, now); err != nil {
		return QuorumCertificateRequests{}, err
	}
	record = quorumCSRRecord{Public: QuorumCertificateRequests{Request: request}, Expires: now.Add(quorumCSRLifetime)}
	defer record.clear()
	peer, client := validatedNodeURL(request.PeerURL), validatedNodeURL(request.ClientURL)
	record.Public.Peer, record.Peer, err = newQuorumCSR(nodeID, peer.Hostname())
	if err == nil {
		record.Public.Server, record.Server, err = newQuorumCSR(nodeID, client.Hostname())
	}
	if err == nil {
		record.Public.Observer, record.Observe, err = newQuorumCSR(nodeID, "")
	}
	if err != nil {
		return QuorumCertificateRequests{}, err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return QuorumCertificateRequests{}, err
	}
	defer clear(raw)
	if err := publishQuorumFile(dir, quorumCSRDir, file, raw, 0600); err != nil {
		return QuorumCertificateRequests{}, err
	}
	return record.Public, nil
}

func lockedQuorumCSR(create bool) (int, func(), error) {
	if create {
		parent, err := openEnrollmentParent(filepath.Dir(quorumCSRDir))
		if err != nil {
			return -1, nil, err
		}
		defer unix.Close(parent)
		err = unix.Mkdirat(parent, filepath.Base(quorumCSRDir), 0700)
		if !errors.Is(err, unix.EEXIST) {
			if err != nil {
				return -1, nil, err
			}
			if err := unix.Fsync(parent); err != nil {
				return -1, nil, err
			}
		}
	}
	dir, err := openOwnershipDirectory(quorumCSRDir)
	if err != nil {
		return -1, nil, err
	}
	lock, err := unix.Openat(dir, ".lock", unix.O_RDWR|unix.O_CREAT|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		_ = unix.Close(dir)
		return -1, nil, err
	}
	closeDir := func() { _ = unix.Close(lock); _ = unix.Close(dir) }
	var info unix.Stat_t
	if err := unix.Fstat(lock, &info); err != nil || info.Uid != 0 || info.Mode != unix.S_IFREG|0600 {
		closeDir()
		return -1, nil, ErrQuorumNodeConfiguration
	}
	if err := unix.Flock(lock, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		closeDir()
		return -1, nil, err
	}
	return dir, closeDir, nil
}

func readQuorumCSRRecord(dir int, file string) (quorumCSRRecord, error) {
	var record quorumCSRRecord
	raw, err := readOwnershipFile(dir, file, MaxQuorumCSR)
	if err != nil {
		return record, err
	}
	defer clear(raw)
	if decodeQuorumRecord(raw, &record) != nil {
		record.clear()
		return quorumCSRRecord{}, ErrQuorumNodeConfiguration
	}
	return record, nil
}

func pruneQuorumCSR(dir int, now time.Time) error {
	list, err := os.ReadDir(quorumCSRDir)
	if err != nil {
		return err
	}
	active := 0
	removed := false
	for _, entry := range list {
		id, found := strings.CutSuffix(entry.Name(), ".json")
		if !found || !uuidPattern.MatchString(id) {
			continue
		}
		record, err := readQuorumCSRRecord(dir, entry.Name())
		if err != nil {
			return err
		}
		record.clear()
		if now.Before(record.Expires) {
			active++
			continue
		}
		if err := unix.Unlinkat(dir, entry.Name(), 0); err != nil {
			return err
		}
		removed = true
	}
	if removed {
		if err := unix.Fsync(dir); err != nil {
			return err
		}
	}
	if active >= quorumCSRCapacity {
		return ErrQuorumNodeConfiguration
	}
	return nil
}

func resolveQuorumProvisionKeys(request QuorumProvisionRequest) (QuorumProvisionBundle, *quorumKeyBinding, bool, error) {
	bundle := request.Bundle
	if bundle.KeyRequestID == "" {
		return bundle, nil, false, nil
	}
	id := bundle.KeyRequestID
	raw, err := json.Marshal(request)
	if err != nil {
		return QuorumProvisionBundle{}, nil, false, err
	}
	ref := &quorumKeyBinding{ID: id, Digest: fmt.Sprintf("%x", sha256.Sum256(raw))}
	bundle.KeyRequestID = ""
	plan, err := readExistingQuorumPlan()
	if err == nil {
		if plan.KeyBinding == nil || *plan.KeyBinding != *ref {
			return QuorumProvisionBundle{}, nil, false, ErrQuorumNodeConfiguration
		}
		bundle.Node.PeerTLS.Key, bundle.Node.ClientTLS.Key = plan.Bundle.PeerTLS.Key, plan.Bundle.ClientTLS.Key
		return bundle, ref, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return QuorumProvisionBundle{}, nil, false, err
	}
	dir, closeDir, err := lockedQuorumCSR(false)
	if err != nil {
		return QuorumProvisionBundle{}, nil, false, err
	}
	defer closeDir()
	record, err := readQuorumCSRRecord(dir, id+".json")
	if err != nil {
		return QuorumProvisionBundle{}, nil, false, err
	}
	expected := QuorumKeyRequest{ID: id, ClusterID: bundle.Node.ClusterID, NodeID: bundle.Node.NodeID,
		MemberID: request.MemberID, PeerURL: bundle.Node.PeerURL, ClientURL: bundle.Node.ClientURL}
	if !time.Now().UTC().Before(record.Expires) || !record.Public.ValidFor(expected) {
		record.clear()
		return QuorumProvisionBundle{}, nil, false, ErrQuorumNodeConfiguration
	}
	bundle.Node.PeerTLS.Key, bundle.Node.ClientTLS.Key, bundle.Ownership.ClientKey = record.Peer, record.Server, record.Observe
	return bundle, ref, false, nil
}

func readExistingQuorumPlan() (quorumNodePlan, error) {
	var plan quorumNodePlan
	dir, err := openOwnershipDirectory(quorumConfigDir)
	if err != nil {
		return plan, err
	}
	defer unix.Close(dir)
	raw, err := readOwnershipFile(dir, "member.json", MaxQuorumNodeBundle)
	if err != nil {
		return plan, err
	}
	defer clear(raw)
	if err := decodeQuorumRecord(raw, &plan); err != nil {
		clear(plan.Bundle.PeerTLS.Key)
		clear(plan.Bundle.ClientTLS.Key)
		return quorumNodePlan{}, err
	}
	return plan, nil
}

func removeQuorumCSR(ref *quorumKeyBinding) error {
	if ref == nil {
		return nil
	}
	dir, closeDir, err := lockedQuorumCSR(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeDir()
	if err := unix.Unlinkat(dir, ref.ID+".json", 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return unix.Fsync(dir)
}
