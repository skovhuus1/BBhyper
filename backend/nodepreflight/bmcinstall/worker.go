package bmcinstall

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/nodepreflight/redfish"
)

func (s *Service) Run(ctx context.Context, log *slog.Logger) {
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	for ctx.Err() == nil {
		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		launch, lease, sealed, expires, err := s.claim(read)
		cancel()
		switch {
		case err == nil:
			if err := s.execute(ctx, launch, lease, sealed, expires); err != nil && ctx.Err() == nil {
				log.Error("record BMC launch", "launch", launch.ID, "error", err.Error())
			}
			continue
		case !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil:
			log.Error("claim BMC launch", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
	}
}

func (s *Service) claim(ctx context.Context) (Launch, string, []byte, time.Time, error) {
	_, err := s.db.Exec(ctx, `UPDATE bmc_installer_launches SET
		status=CASE WHEN power_requested_at IS NULL THEN 'failed' ELSE 'needs_check' END,
		reason=CASE WHEN power_requested_at IS NULL THEN 'credentials_expired' ELSE 'power_unconfirmed' END,
		credentials=NULL,lease_token=NULL,lease_until=NULL,updated_at=now()
		WHERE status IN ('queued','running') AND credential_expiry<=now()
		AND (lease_until IS NULL OR lease_until<=now())`)
	if err != nil {
		return Launch{}, "", nil, time.Time{}, err
	}
	var launch Launch
	var lease string
	var sealed []byte
	var expires time.Time
	err = s.db.QueryRow(ctx, `WITH next_launch AS (
		SELECT id AS candidate_id FROM bmc_installer_launches
		WHERE credential_expiry>now() AND (status='queued' OR (status='running' AND lease_until<=now()))
		ORDER BY created_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
	)
	UPDATE bmc_installer_launches SET status='running',lease_token=gen_random_uuid(),
		lease_until=now()+interval '60 seconds',updated_at=now()
	FROM next_launch WHERE id=candidate_id
	RETURNING `+launchColumns+`,lease_token::text,credentials,credential_expiry`).
		Scan(append(launch.fields(), &lease, &sealed, &expires)...)
	return launch, lease, sealed, expires, err
}

func (s *Service) execute(ctx context.Context, launch Launch, lease string, sealed []byte, expires time.Time) error {
	deadline := time.Now().Add(20 * time.Minute)
	if expires.Before(deadline) {
		deadline = expires
	}
	work, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.keepLease(work, cancel, launch.ID, lease)
	}()
	status, reason, power := s.perform(work, launch, lease, sealed)
	cancel()
	<-stopped
	if ctx.Err() != nil {
		return ctx.Err()
	}
	record, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	return s.finish(record, launch, lease, status, reason, power)
}

func (s *Service) keepLease(ctx context.Context, cancel context.CancelFunc, id, lease string) {
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			pulse, stop := context.WithTimeout(ctx, 5*time.Second)
			result, err := s.db.Exec(pulse, `UPDATE bmc_installer_launches
				SET lease_until=now()+interval '60 seconds' WHERE id=$1 AND lease_token=$2 AND lease_until>now()`, id, lease)
			stop()
			if err != nil || result.RowsAffected() != 1 {
				cancel()
				return
			}
		}
	}
}

func (s *Service) perform(ctx context.Context, launch Launch, lease string, sealed []byte) (status, reason, power string) {
	failed, failure := "failed", "target_unverified"
	if launch.PowerRequest != nil {
		failed, failure = "needs_check", "power_unconfirmed"
	}
	plain, err := s.vault.Open("bmc-installer:"+launch.ID, sealed)
	if err != nil {
		return failed, failure, ""
	}
	defer clear(plain)
	var credentials Credentials
	if err := json.Unmarshal(plain, &credentials); err != nil {
		return failed, failure, ""
	}
	client, err := launch.client(ctx, credentials)
	if err != nil {
		return failed, failure, ""
	}
	defer client.CloseIdleConnections()
	if launch.PowerRequest != nil {
		power, err := client.PowerState(ctx, launch.System, launch.UUID)
		if err == nil && power == "On" {
			return "started", "", power
		}
		return "needs_check", "power_unconfirmed", power
	}
	report, err := client.Inspect(ctx, launch.System, launch.UUID)
	if err != nil {
		return "failed", "target_unverified", ""
	}
	if report.PowerState != "Off" || !report.CanSetBootOnce ||
		!slices.ContainsFunc(report.Slots, func(slot redfish.Slot) bool { return slot.Path == launch.Slot }) {
		return "failed", "target_not_ready", observedPower(report.PowerState)
	}
	media, err := s.signedMedia()
	if err != nil || media.ID != launch.Manifest {
		return "failed", "media_unavailable", "Off"
	}
	image, err := redfish.VerifyISO(ctx, media.address, media.ca, media.manifest, media.sig, media.key)
	if err != nil {
		return "failed", "media_unverified", ""
	}
	attached, err := client.Attach(ctx, launch.System, launch.UUID, launch.Slot, image)
	if err != nil {
		return "failed", "media_not_mounted", ""
	}
	var registrationAddress string
	if launch.RegistrationSlot != "" {
		media, _, err := s.registrationMedia(ctx, launch.ID)
		if err != nil {
			return "failed", "registration_media_unavailable", "Off"
		}
		registrationAddress = media.Origin + RegistrationMediaPath(launch.ID)
		if err := client.AttachRegistration(ctx, launch.System, launch.UUID, launch.RegistrationSlot,
			registrationAddress, media.Credential); err != nil {
			return "failed", "registration_media_not_mounted", ""
		}
	}
	if err := client.SetOpticalBootOnce(ctx, launch.System, launch.UUID, attached.Slot, image); err != nil {
		return "failed", "boot_not_confirmed", ""
	}
	if err := client.PowerOnInstaller(ctx, attached, image, func() error {
		if registrationAddress != "" {
			if err := client.ConfirmRegistration(ctx, launch.System, launch.UUID, launch.RegistrationSlot, registrationAddress); err != nil {
				return err
			}
		}
		return s.reservePower(ctx, launch, lease)
	}); err != nil {
		// finish re-reads the durable power marker. A lost commit response or
		// an unreachable BMC must never turn recorded intent into a fresh start.
		return "failed", "power_not_requested", ""
	}
	return "started", "", "On"
}

func observedPower(value string) string {
	switch value {
	case "On", "Off", "PoweringOn", "PoweringOff", "Paused":
		return value
	}
	return ""
}

func (l Launch) client(ctx context.Context, credentials Credentials) (*redfish.Client, error) {
	if !credentials.Valid() || credentials.certificateHash() != l.certificateHash {
		return nil, ErrInput
	}
	return redfish.NewManagement(ctx, l.Origin, strings.TrimSpace(credentials.Username), credentials.Password, []byte(credentials.Certificate))
}

func (s *Service) reservePower(ctx context.Context, launch Launch, lease string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE bmc_installer_launches SET power_requested_at=now(),updated_at=now()
			WHERE id=$1 AND lease_token=$2 AND lease_until>now() AND credential_expiry>now()
			AND status='running' AND power_requested_at IS NULL`, launch.ID, lease)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return ErrState
		}
		return audit(ctx, tx, launch, launch.actor, "node.bmc.power", "requested")
	})
}

func (s *Service) finish(ctx context.Context, launch Launch, lease, status, reason, power string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var saved string
		err := tx.QueryRow(ctx, `UPDATE bmc_installer_launches SET
			status=CASE WHEN power_requested_at IS NOT NULL AND $3='failed' THEN 'needs_check' ELSE $3 END,
			reason=CASE WHEN power_requested_at IS NOT NULL AND $3='failed' THEN 'power_unconfirmed' ELSE $4 END,
			power_state=$5,credentials=NULL,lease_token=NULL,lease_until=NULL,updated_at=now()
			WHERE id=$1 AND lease_token=$2 AND lease_until>now() AND status='running' RETURNING status`,
			launch.ID, lease, status, reason, power).Scan(&saved)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, launch, launch.actor, "node.bmc.launch", saved)
	})
}

// Check reads the authenticated physical power state. Closing a recorded but
// unconfirmed attempt also requires an explicit approval and a fresh Off read.
func (s *Service) Check(ctx context.Context, actor auth.User, id string, credentials Credentials, closeAttempt bool) (Launch, error) {
	launch, err := s.find(ctx, id, actor.OrganizationID)
	if err != nil {
		return Launch{}, err
	}
	if launch.Status != "needs_check" || launch.PowerRequest == nil {
		return Launch{}, ErrState
	}
	client, err := launch.client(ctx, credentials)
	if err != nil {
		return Launch{}, ErrCheck
	}
	defer client.CloseIdleConnections()
	power, err := client.PowerState(ctx, launch.System, launch.UUID)
	if err != nil {
		return Launch{}, ErrCheck
	}
	status, reason := "needs_check", "power_unconfirmed"
	switch {
	case closeAttempt && (power != "Off" || time.Since(*launch.PowerRequest) < 2*time.Minute):
		return Launch{}, ErrState
	case closeAttempt:
		status, reason = "closed", ""
	case power == "On":
		status, reason = "started", ""
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE bmc_installer_launches SET status=$3,reason=$4,power_state=$5,updated_at=now()
			WHERE id=$1 AND organization_id=$2 AND status='needs_check' RETURNING `+launchColumns,
			id, actor.OrganizationID, status, reason, power).Scan(launch.fields()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrState
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, launch, actor.ID, "node.bmc.check", status)
	})
	return launch, err
}
