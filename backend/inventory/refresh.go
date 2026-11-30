package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

func (s *Service) Refresh(ctx context.Context, user auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return s.refresh(ctx, user.OrganizationID, id, &user)
}

func (s *Service) refresh(ctx context.Context, organizationID, id string, actor *auth.User) error {
	var endpoint, expectedID string
	var ciphertext []byte
	var started time.Time
	err := s.db.QueryRow(ctx, `SELECT h.endpoint,h.agent_id::text,c.ciphertext,clock_timestamp()
		FROM host_connections h JOIN host_credentials c ON c.host_id=h.id WHERE h.organization_id=$1 AND h.id=$2`,
		organizationID, id).Scan(&endpoint, &expectedID, &ciphertext, &started)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	encoded, err := s.vault.Open("host:"+id, ciphertext)
	if err != nil {
		return err
	}
	defer clear(encoded)
	var key credential
	if err := json.Unmarshal(encoded, &key); err != nil {
		return err
	}
	snapshot, probeErr := s.discover(ctx, endpoint, key)
	if probeErr == nil && snapshot.AgentID != expectedID {
		probeErr = ErrIdentity
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		updated, err := tx.Exec(ctx, `UPDATE host_connections SET last_attempt=$1
			WHERE id=$2 AND organization_id=$3 AND last_attempt<$1`, started, id, organizationID)
		if err != nil || updated.RowsAffected() == 0 {
			return err
		}
		result := "failed"
		if probeErr != nil {
			if _, err := tx.Exec(ctx, "UPDATE host_connections SET status='unreachable' WHERE id=$1", id); err != nil {
				return err
			}
		} else {
			var observed time.Time
			if err := tx.QueryRow(ctx, `UPDATE host_connections SET hostname=$2,version=$3,kernel=$4,
				capabilities=$5,status='reachable',last_contact=clock_timestamp() WHERE id=$1 RETURNING last_contact`,
				id, snapshot.Hostname, snapshot.Version, snapshot.Kernel, snapshot.Capabilities).Scan(&observed); err != nil {
				return err
			}
			if err := saveResources(ctx, tx, id, observed, snapshot); err != nil {
				return err
			}
			result = "success"
		}
		if actor != nil {
			return audit(ctx, tx, *actor, id, "host.refresh", result)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return probeErr
}

// Poll refreshes active connections even when nobody has the dashboard open.
func (s *Service) Poll(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.pollBatch(ctx, log); err != nil && ctx.Err() == nil {
			log.Error("could not schedule host inventory refresh", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) pollBatch(ctx context.Context, log *slog.Logger) error {
	rows, err := s.db.Query(ctx, `SELECT organization_id::text,id::text FROM host_connections
		WHERE last_attempt<now()-interval '30 seconds' ORDER BY last_attempt,id LIMIT 16`)
	if err != nil {
		return err
	}
	type target struct{ org, id string }
	targets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (target, error) {
		var host target
		err := row.Scan(&host.org, &host.id)
		return host, err
	})
	if err != nil {
		return err
	}
	var group sync.WaitGroup
	for _, host := range targets {
		group.Go(func() {
			probe, cancel := context.WithTimeout(ctx, 19*time.Second)
			defer cancel()
			err := s.refresh(probe, host.org, host.id, nil)
			var remote *RemoteError
			if err != nil && ctx.Err() == nil && !errors.As(err, &remote) && !errors.Is(err, ErrIdentity) && !errors.Is(err, ErrNotFound) {
				log.Error("could not persist host inventory refresh", "host", host.id, "error", err.Error())
			}
		})
	}
	group.Wait()
	return nil
}
