package notifications

import (
	"context"
	"github.com/jackc/pgx/v5"
	"virtualization-platform/update-engine"
)

// ObserveUpdate is called only after a successful signature-aware check.
// Failed checks must not silently resolve the last available release.
func (s *Service) ObserveUpdate(ctx context.Context, org, channel, version string) error {
	if !update.ValidChannel(channel) || version != "" && !validLabel(version, 128) {
		return ErrInput
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var subject string
		if err := tx.QueryRow(ctx, "SELECT md5(id::text||'/update/'||$2::text)::uuid::text FROM organizations WHERE id=$1 FOR UPDATE", org, channel).Scan(&subject); err != nil {
			return err
		}
		source := channel + " · " + version
		if _, err := tx.Exec(ctx, `UPDATE alerts SET resolved_at=clock_timestamp()
 WHERE organization_id=$1 AND kind='update.available' AND subject_id=$2 AND resolved_at IS NULL AND source_name<>$3`, org, subject, source); err != nil {
			return err
		}
		if version == "" {
			return nil
		}
		_, err := tx.Exec(ctx, "SELECT record_alert($1,NULL,$2,'update.available','info',$3)", org, subject, source)
		return err
	})
}
