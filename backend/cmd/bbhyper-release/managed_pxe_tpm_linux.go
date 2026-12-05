package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/google/go-tpm/tpm2/transport"
	"github.com/google/go-tpm/tpm2/transport/linuxtpm"
	"virtualization-platform/backend/nodejoin"
)

const pendingPXEJoinPath = "/etc/bbhyper/pending-pxe-join.json"

type pendingPXEJoin struct {
	BootValue string    `json:"bootValue"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func openEnrollmentTPM() (transport.TPMCloser, error) {
	tpm, err := linuxtpm.Open("/dev/tpmrm0")
	if errors.Is(err, os.ErrNotExist) {
		return linuxtpm.Open("/dev/tpm0")
	}
	return tpm, err
}

func printPXETPMIdentity() error {
	id := nodejoin.SystemUUID()
	if id == "" {
		return nodejoin.ErrIdentity
	}
	tpm, err := openEnrollmentTPM()
	if err != nil {
		return err
	}
	defer tpm.Close()
	fingerprint, err := nodejoin.PXETPMFingerprint(tpm)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		SystemUUID     string `json:"systemUuid"`
		TPMFingerprint string `json:"tpmFingerprint"`
	}{id, fingerprint})
}

func fetchPXETPMJoin(ctx context.Context, bootValue string) error {
	if err := nodejoin.ValidatePXEBootValue(bootValue); err != nil {
		return err
	}
	target, err := installedJoinTarget()
	if err != nil {
		return err
	}
	tpm, err := openEnrollmentTPM()
	if err != nil {
		return err
	}
	defer tpm.Close()
	data, err := nodejoin.FetchTPMPairedProfile(ctx, tpm, bootValue, target)
	defer clear(data)
	if err != nil {
		return err
	}
	profile, err := nodejoin.DecodeProfile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	return stageJoinProfile(profile, data)
}

func preparePXETPMJoin(ctx context.Context, bootValue string) error {
	if err := nodejoin.ValidatePXEBootValue(bootValue); err != nil {
		return err
	}
	prior, err := readPendingPXEJoin()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && prior.BootValue != bootValue {
		return nodejoin.ErrIdentity
	}
	if errors.Is(err, os.ErrNotExist) {
		data, err := json.Marshal(pendingPXEJoin{BootValue: bootValue, ExpiresAt: time.Now().Add(24 * time.Hour).UTC()})
		if err != nil {
			return err
		}
		if err := writeJoinState(pendingPXEJoinPath, data, 0600); err != nil {
			return err
		}
	}
	if err := finishPXETPMJoin(ctx, bootValue); err != nil {
		fmt.Fprintln(os.Stderr, "BBHyper will retry approved TPM registration after boot.")
	}
	return nil
}

func readPendingPXEJoin() (pendingPXEJoin, error) {
	var pending pendingPXEJoin
	data, err := boundedFile(pendingPXEJoinPath, nodejoin.MaxPXEBootValue+256)
	if err != nil {
		return pending, err
	}
	if json.Unmarshal(data, &pending) != nil || pending.ExpiresAt.IsZero() || nodejoin.ValidatePXEBootValue(pending.BootValue) != nil {
		return pending, nodejoin.ErrPairing
	}
	return pending, nil
}

func retryPXETPMJoin(ctx context.Context) (bool, error) {
	pending, err := readPendingPXEJoin()
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !time.Now().Before(pending.ExpiresAt) {
		return false, clearPendingPXEJoin()
	}
	err = finishPXETPMJoin(ctx, pending.BootValue)
	return err == nil, err
}

func finishPXETPMJoin(ctx context.Context, bootValue string) error {
	if err := fetchPXETPMJoin(ctx, bootValue); err != nil {
		return err
	}
	return clearPendingPXEJoin()
}

func clearPendingPXEJoin() error {
	err := os.Remove(pendingPXEJoinPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
