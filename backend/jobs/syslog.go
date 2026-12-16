package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
)

// A successful TCP write followed by a database failure can deliver twice.
// Receivers can deduplicate with the sequence in the JSON body.
func (s *Service) forwardEvent(ctx context.Context, address string) (bool, error) {
	sent := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var seq int64
		var agent string
		var timestamp time.Time
		var data json.RawMessage
		err := tx.QueryRow(ctx, `SELECT sequence,agent_id::text,occurred_at,to_jsonb(h)-'forwarded_at'
 FROM node_history h WHERE forwarded_at IS NULL ORDER BY sequence LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&seq, &agent, &timestamp, &data)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		d := net.Dialer{Timeout: 3 * time.Second}
		c, err := d.DialContext(ctx, "tcp", address)
		if err != nil {
			return err
		}
		defer c.Close()
		if err = c.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
			return err
		}
		message := fmt.Sprintf("<134>1 %s %s bbhyper - node - %s", timestamp.UTC().Format("2006-01-02T15:04:05.000000Z"), agent, data)
		if _, err = fmt.Fprintf(c, "%d %s", len(message), message); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE node_history SET forwarded_at=now() WHERE sequence=$1", seq)
		sent = err == nil
		return err
	})
	return sent, err
}

func (s *Service) RunSyslog(ctx context.Context, log *slog.Logger, address string) {
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 8*time.Second)
		sent, err := s.forwardEvent(work, address)
		cancel()
		if sent && err == nil {
			continue
		}
		delay := 2 * time.Second
		if err != nil {
			log.Warn("Syslog delivery deferred")
			delay = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
