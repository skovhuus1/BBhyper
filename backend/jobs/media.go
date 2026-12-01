package jobs

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/media"
)

type ISOInput struct {
	ID string `json:"id"`
	media.Request
	Catalog *CatalogOrigin `json:"-"`
}

type CatalogOrigin struct {
	ID      string `json:"id"`
	Product string `json:"product"`
	Version string `json:"version"`
	Signer  string `json:"signer"`
}

type ISOPublicRequest struct {
	Name         string         `json:"name"`
	Source       string         `json:"source"`
	SHA256       string         `json:"sha256,omitempty"`
	MiBPerSecond int64          `json:"mibPerSecond,omitempty"`
	Temporary    bool           `json:"temporary,omitempty"`
	Catalog      *CatalogOrigin `json:"catalog,omitempty"`
}

func (s *Service) SubmitISOs(ctx context.Context, actor auth.User, host string, items []ISOInput) ([]Job, error) {
	if !agent.ValidID(host) || len(items) == 0 || len(items) > 30 {
		return nil, ErrInvalid
	}
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b ISOInput) int { return strings.Compare(a.ID, b.ID) })
	names := make(map[string]bool, len(items))
	for i := range items {
		item := &items[i]
		if !agent.ValidID(item.ID) || item.Temporary || (i > 0 && items[i-1].ID == item.ID) {
			return nil, ErrInvalid
		}
		request, err := item.Normalize()
		if err != nil {
			return nil, err
		}
		if names[request.Name] {
			return nil, ErrInvalid
		}
		names[request.Name] = true
		item.Request = request
	}
	result := make([]Job, 0, len(items))
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := lockMediaSubmissions(ctx, tx, host); err != nil {
			return err
		}
		for _, item := range items {
			job, err := s.enqueueISO(ctx, tx, actor, host, item)
			if err != nil {
				return err
			}
			result = append(result, job)
		}
		return nil
	})
	return result, err
}

func (s *Service) enqueueISO(ctx context.Context, tx pgx.Tx, actor auth.User, host string, item ISOInput) (Job, error) {
	request, err := publicISORequest(item)
	if err != nil {
		return Job{}, ErrInvalid
	}
	job, created, err := enqueue(ctx, tx, actor, host, item.ID, DownloadISO, request)
	if err != nil {
		return Job{}, err
	}
	return job, s.saveSource(ctx, tx, job.ID, item.URL, created)
}

func publicISORequest(item ISOInput) (ISOPublicRequest, error) {
	source, err := url.Parse(item.URL)
	if err != nil {
		return ISOPublicRequest{}, err
	}
	return ISOPublicRequest{Name: item.Name, Source: source.Host, SHA256: item.SHA256, MiBPerSecond: item.MiBPerSecond,
		Temporary: item.Temporary, Catalog: item.Catalog}, nil
}

func (s *Service) saveSource(ctx context.Context, tx pgx.Tx, id, url string, created bool) error {
	if !created {
		existing, err := s.source(ctx, tx, id)
		if err == nil && existing != url {
			err = ErrConflict
		}
		return err
	}
	ciphertext, err := s.vault.Seal("iso-job:"+id, []byte(url))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO iso_job_sources (job_id,ciphertext) VALUES ($1,$2)", id, ciphertext)
	return err
}

type rowQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Service) source(ctx context.Context, query rowQueryer, id string) (string, error) {
	var ciphertext []byte
	if err := query.QueryRow(ctx, "SELECT ciphertext FROM iso_job_sources WHERE job_id=$1", id).Scan(&ciphertext); err != nil {
		return "", err
	}
	value, err := s.vault.Open("iso-job:"+id, ciphertext)
	if err != nil {
		return "", err
	}
	defer clear(value)
	return string(value), nil
}

func (s *Service) importISO(ctx context.Context, job Job, lease string) (media.Result, error) {
	var request ISOPublicRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return media.Result{}, err
	}
	return s.transferISO(ctx, job, lease, request)
}

func (s *Service) transferISO(ctx context.Context, job Job, lease string, request ISOPublicRequest) (media.Result, error) {
	lookup, stopLookup := context.WithTimeout(ctx, 5*time.Second)
	source, err := s.source(lookup, s.db, job.ID)
	stopLookup()
	if err != nil {
		return media.Result{}, err
	}
	work, stop := context.WithCancel(ctx)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	result, err := s.downloadISO(work, job.OrganizationID, job.HostID, job.ID,
		media.Request{Name: request.Name, URL: source, SHA256: request.SHA256, MiBPerSecond: request.MiBPerSecond, Temporary: request.Temporary},
		func(progress media.Progress) error { return s.jobProgress(work, job.ID, lease, &progress) })
	stop()
	<-heartbeat
	return result, err
}

func (s *Service) maintainLease(work context.Context, stop context.CancelFunc, id, lease string) <-chan struct{} {
	heartbeat := make(chan struct{})
	go func() {
		defer close(heartbeat)
		timer := time.NewTicker(10 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-timer.C:
				if err := s.jobProgress(work, id, lease, nil); err != nil {
					stop()
					return
				}
			}
		}
	}()
	return heartbeat
}

func (s *Service) jobProgress(ctx context.Context, id, lease string, progress *media.Progress) error {
	query, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var payload any
	if progress != nil {
		payload = *progress
	}
	change, err := s.db.Exec(query, `UPDATE jobs SET progress=COALESCE($3::jsonb,progress),lease_until=now()+interval '60 seconds'
		WHERE id=$1 AND lease_token=$2 AND status='running'`, id, lease, payload)
	if err == nil && change.RowsAffected() != 1 {
		return ErrConflict
	}
	return err
}
