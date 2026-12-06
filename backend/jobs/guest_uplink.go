package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/network-engine"
)

const ChangeGuestUplink = "network.uplink.change"

var ErrGuestUplinkPreview = errors.New("guest uplink preview is missing or expired")

type GuestUplinkPreview struct {
	network.UplinkPlan
	Token string `json:"previewToken"`
}

type guestUplinkReceipt struct {
	Plan      network.UplinkPlan
	ExpiresAt int64
}

func guestUplinkPreviewScope(actor auth.User, hostID, id string) string {
	return "guest-uplink-preview:" + actor.OrganizationID + ":" + actor.ID + ":" + hostID + ":" + id
}

func (s *Service) IssueGuestUplinkPreview(actor auth.User, hostID, id string, plan network.UplinkPlan) (GuestUplinkPreview, error) {
	body, err := json.Marshal(guestUplinkReceipt{Plan: plan, ExpiresAt: time.Now().Add(10 * time.Minute).Unix()})
	if err != nil {
		return GuestUplinkPreview{}, err
	}
	sealed, err := s.vault.Seal(guestUplinkPreviewScope(actor, hostID, id), body)
	if err != nil {
		return GuestUplinkPreview{}, err
	}
	return GuestUplinkPreview{UplinkPlan: plan, Token: base64.RawURLEncoding.EncodeToString(sealed)}, nil
}

func (s *Service) validGuestUplinkPreview(actor auth.User, hostID, id string, preview GuestUplinkPreview) bool {
	if preview.Token == "" || len(preview.Token) > 40<<10 {
		return false
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(preview.Token)
	if err != nil {
		return false
	}
	body, err := s.vault.Open(guestUplinkPreviewScope(actor, hostID, id), sealed)
	if err != nil {
		return false
	}
	var receipt guestUplinkReceipt
	return json.Unmarshal(body, &receipt) == nil && receipt.ExpiresAt >= time.Now().Unix() && receipt.Plan.Equal(preview.UplinkPlan)
}

func (s *Service) SubmitGuestUplink(ctx context.Context, actor auth.User, hostID, id string, preview GuestUplinkPreview) (Job, error) {
	plan := preview.UplinkPlan
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !plan.Valid() || (plan.After != nil && plan.After.Operation != id) {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, hostID); err != nil {
			return err
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, hostID, id, ChangeGuestUplink, plan)
		if err == nil && created && !s.validGuestUplinkPreview(actor, hostID, id, preview) {
			return ErrGuestUplinkPreview
		}
		return err
	})
	return job, err
}

func (s *Service) changeGuestUplink(ctx context.Context, job Job) (any, error) {
	var plan network.UplinkPlan
	if err := json.Unmarshal(job.Request, &plan); err != nil {
		return nil, err
	}
	if s.applyGuestUplink == nil {
		return nil, agent.VMError{Code: "uplink_unsupported"}
	}
	ctx, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	return s.applyGuestUplink(ctx, job.OrganizationID, job.HostID, job.ID, plan)
}
