package inventory

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/nodejoin"
	update "virtualization-platform/update-engine"
)

var ErrPXETPMApproval = errors.New("the TPM already has a current approval for this system and installer version")

func (s *Service) IssuePXETPMJoin(ctx context.Context, actor auth.User, launchID string, target ManagedJoinTarget,
	installation nodejoin.PairingTarget, fingerprint, origin, trust string) (string, time.Time, error) {
	if !update.ValidID(fingerprint) || !update.VersionAtLeast(installation.Version, "0.1.0-dev.130") {
		return "", time.Time{}, ErrInput
	}
	bootValue, err := nodejoin.PXEBootValue(origin, trust)
	if err != nil {
		return "", time.Time{}, err
	}
	// Give this encrypted delivery payload an independent, undisclosed code
	// digest. The code reader also excludes TPM approvals explicitly.
	secret, err := nodejoin.RandomSecret()
	if err != nil {
		return "", time.Time{}, err
	}
	profile, err := s.issueManagedJoin(ctx, actor, launchID, target, origin, trust, joinDelivery{
		secret: secret, pxe: &installation, tpmFingerprint: fingerprint,
	}, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	return bootValue, profile.ExpiresAt, nil
}

func reservePXETPMIdentity(ctx context.Context, tx pgx.Tx, launchID string, profile *nodejoin.Profile, fingerprint string) error {
	// Serialize overlapping approvals before checking their active grants.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "bbhyper-pxe-tpm:"+fingerprint); err != nil {
		return err
	}
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_installer_registrations i
		JOIN managed_node_joins j ON j.launch_id=i.id WHERE i.pxe_ek_sha256=$1 AND i.system_uuid=$2 AND i.version=$3
		AND i.id<>$4 AND j.grant_digest IS NOT NULL AND j.expires_at>now())`,
		fingerprint, profile.SystemUUID, profile.Version, launchID).Scan(&exists)
	if err != nil {
		return err
	}
	if exists {
		return ErrPXETPMApproval
	}
	return nil
}

func (s *Service) ReadPXETPMJoin(ctx context.Context, request nodejoin.TPMProfileRequest) ([]byte, error) {
	recipient, err := request.Recipient()
	if err != nil || !update.ValidVersion(request.Version) {
		return nil, ErrJoinDenied
	}
	var id string
	var sealed []byte
	err = s.db.QueryRow(ctx, `SELECT j.launch_id::text,j.delivery_payload FROM managed_node_joins j
		JOIN node_installer_registrations i ON i.id=j.launch_id
		WHERE i.pxe_ek_sha256=$1 AND i.system_uuid=$2 AND i.version=$3 AND i.bmc_launch_id IS NULL
		AND j.expires_at>now() AND j.enrolled_at IS NULL AND j.grant_digest IS NOT NULL AND j.delivery_payload IS NOT NULL`,
		recipient.Fingerprint, request.SystemUUID, request.Version).Scan(&id, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrJoinDenied
	}
	if err != nil {
		return nil, err
	}
	plain, err := s.vault.Open("node-join-delivery:"+id, sealed)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	return recipient.Wrap(plain)
}
