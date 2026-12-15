package jobs

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

var (
	ErrUbuntuProfile     = errors.New("invalid Ubuntu installation profile")
	ErrUbuntuUnavailable = errors.New("Ubuntu installation is unavailable on the selected host")
)

type UbuntuOptions struct {
	Network  *compute.UbuntuNetwork `json:"network,omitempty"`
	Hostname string                 `json:"hostname"`
	Username string                 `json:"username"`
	Password string                 `json:"password,omitempty"`
	SSHKeys  []string               `json:"sshKeys,omitempty"`
	Timezone string                 `json:"timezone,omitempty"`
}

func (s *Service) ubuntuProfile(ctx context.Context, id string, input UbuntuOptions) (compute.UbuntuProfile, error) {
	profile := compute.UbuntuProfile{
		Network: input.Network, Hostname: input.Hostname, Username: input.Username, SSHKeys: input.SSHKeys, Timezone: input.Timezone,
	}
	if input.Password != "" {
		if len(input.Password) < 12 || len(input.Password) > 128 || strings.ContainsFunc(input.Password, unicode.IsControl) {
			return compute.UbuntuProfile{}, ErrUbuntuProfile
		}
		hashContext, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(hashContext, "openssl", "passwd", "-6", "-salt", s.vault.UbuntuPasswordSalt(id), "-stdin")
		cmd.Stdin = strings.NewReader(input.Password + "\n")
		hash, err := cmd.Output()
		if err != nil {
			return compute.UbuntuProfile{}, errors.New("could not hash the Ubuntu guest password")
		}
		defer clear(hash)
		profile.PasswordHash = strings.TrimSpace(string(hash))
	}
	result, err := profile.Normalize()
	if err != nil {
		return compute.UbuntuProfile{}, ErrUbuntuProfile
	}
	return result, nil
}

func (s *Service) saveUbuntuProfile(ctx context.Context, tx pgx.Tx, id string, profile compute.UbuntuProfile, created bool) error {
	body, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	defer clear(body)
	if !created {
		stored, err := s.readUbuntuProfile(ctx, tx, id)
		if err == nil {
			defer clear(stored)
			if subtle.ConstantTimeCompare(stored, body) != 1 {
				err = ErrConflict
			}
		}
		return err
	}
	sealed, err := s.vault.Seal("ubuntu-job:"+id, body)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO vm_ubuntu_profiles (job_id,ciphertext) VALUES ($1,$2)", id, sealed)
	return err
}

func (s *Service) readUbuntuProfile(ctx context.Context, query rowQueryer, id string) ([]byte, error) {
	var sealed []byte
	if err := query.QueryRow(ctx, "SELECT ciphertext FROM vm_ubuntu_profiles WHERE job_id=$1", id).Scan(&sealed); err != nil {
		return nil, err
	}
	return s.vault.Open("ubuntu-job:"+id, sealed)
}

type ubuntuPending struct{ phase string }

func (ubuntuPending) Error() string { return "Ubuntu installation is in progress" }

const (
	ubuntuReady      = "ubuntu_ready"
	ubuntuInstalling = "ubuntu_installing"
	ubuntuBooting    = "ubuntu_booting"
)

func (s *Service) verifyUbuntuInstall(ctx context.Context, job Job) (agent.VMResult, error) {
	probe, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	result, err := s.verifyUbuntu(probe, job.OrganizationID, job.HostID, job.ID)
	if err != nil {
		return agent.VMResult{}, err
	}
	if result.ID != job.ID {
		return agent.VMResult{}, agent.ErrProtocol
	}
	if result.Phase == compute.UbuntuVerified {
		return result.VMResult, nil
	}
	if !job.InstallationDeadline.After(time.Now()) {
		return agent.VMResult{}, agent.VMError{Code: "vm_autoinstall_timeout"}
	}
	switch result.Phase {
	case compute.UbuntuReady:
		return agent.VMResult{}, ubuntuPending{phase: ubuntuReady}
	case compute.UbuntuInstalling:
		return agent.VMResult{}, ubuntuPending{phase: ubuntuInstalling}
	case compute.UbuntuBooting:
		return agent.VMResult{}, ubuntuPending{phase: ubuntuBooting}
	default:
		return agent.VMResult{}, agent.ErrProtocol
	}
}

func (s *Service) deferUbuntu(ctx context.Context, job Job, lease, phase string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',phase=$3,error_code='',attempts=0,
			installation_deadline=COALESCE(installation_deadline,now()+interval '90 minutes'),
			available_at=now()+interval '5 seconds',lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, phase)
		if err != nil || change.RowsAffected() == 0 || job.Phase == phase {
			return err
		}
		return event(ctx, tx, job.ID, phase, "")
	})
}
