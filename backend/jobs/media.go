package jobs

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

type ISOInput struct {
	ID string `json:"id"`
	media.Request
	Catalog *CatalogOrigin `json:"-"`
}

type isoSource struct {
	URL  string            `json:"url"`
	Auth *media.SourceAuth `json:"auth,omitempty"`
}

type CatalogOrigin struct {
	ID              string `json:"id"`
	Product         string `json:"product"`
	Version         string `json:"version"`
	Signer          string `json:"signer"`
	SignatureOnHost bool   `json:"signatureOnHost,omitempty"`
	Microsoft       bool   `json:"microsoft,omitempty"`
}

type ISOPublicRequest struct {
	Name         string                    `json:"name"`
	Source       string                    `json:"source"`
	SHA256       string                    `json:"sha256,omitempty"`
	SHA512       string                    `json:"sha512,omitempty"`
	Signature    *media.PublisherSignature `json:"publisherSignature,omitempty"`
	MiBPerSecond int64                     `json:"mibPerSecond,omitempty"`
	Temporary    bool                      `json:"temporary,omitempty"`
	StorageID    string                    `json:"storageId,omitempty"`
	Catalog      *CatalogOrigin            `json:"catalog,omitempty"`
}

func (s *Service) SubmitISOs(ctx context.Context, actor auth.User, host string, items []ISOInput) ([]Job, error) {
	if !agent.ValidID(host) || len(items) == 0 || len(items) > 30 {
		return nil, ErrInvalid
	}
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b ISOInput) int { return strings.Compare(a.ID, b.ID) })
	names := make(map[string]bool, len(items))
	requiresURLImport, requiresSHA512 := false, false
	var signers []string
	for i := range items {
		item := &items[i]
		if !agent.ValidID(item.ID) || item.Temporary || (i > 0 && items[i-1].ID == item.ID) {
			return nil, ErrInvalid
		}
		request, err := item.Normalize()
		if err != nil {
			return nil, err
		}
		if request.Signature != nil && item.Catalog == nil {
			return nil, ErrInvalid
		}
		key := request.StorageID + "/" + request.Name
		if names[key] {
			return nil, ErrInvalid
		}
		names[key] = true
		requiresURLImport = requiresURLImport || request.Auth != nil || item.Catalog != nil && item.Catalog.Microsoft
		requiresSHA512 = requiresSHA512 || request.SHA512 != ""
		if signer := request.Signature.ExpectedSigner(); signer != "" && !slices.Contains(signers, signer) {
			signers = append(signers, signer)
		}
		item.Request = request
	}
	result := make([]Job, 0, len(items))
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if requiresURLImport {
			if err := requireISOURL(ctx, tx, actor.OrganizationID, host, false); err != nil {
				return err
			}
		}
		if err := requireISOVerification(ctx, tx, actor.OrganizationID, host, requiresSHA512, signers...); err != nil {
			return err
		}
		if err := LockMediaSubmissions(ctx, tx, host); err != nil {
			return err
		}
		for _, item := range items {
			if err := requireISOStore(ctx, tx, host, item.StorageID); err != nil {
				return err
			}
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
	return job, s.saveSource(ctx, tx, job.ID, item.Request, created)
}

func requireISOURL(ctx context.Context, tx pgx.Tx, org, host string, vm bool) error {
	var supported bool
	if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"isoUrl":true}' AND
		(NOT $3::boolean OR capabilities @> '{"vmCreate":true}') FROM host_connections WHERE id=$1 AND organization_id=$2`,
		host, org, vm).Scan(&supported); err != nil {
		return err
	}
	if !supported {
		return media.Error{Code: "iso_url_unavailable"}
	}
	return nil
}

func requireISOStore(ctx context.Context, query rowQueryer, host, id string) error {
	if id == "" {
		return nil
	}
	var available bool
	err := query.QueryRow(ctx, `SELECT status='reachable' AND capabilities @>
		jsonb_build_object('localIsoStores', jsonb_build_array(jsonb_build_object('id',$2::text)))
		FROM host_connections WHERE id=$1`, host, id).Scan(&available)
	if err != nil {
		return err
	}
	if !available {
		return media.Error{Code: "iso_storage_unavailable"}
	}
	return nil
}

func requireISOVerification(ctx context.Context, query rowQueryer, org, host string, sha512 bool, signers ...string) error {
	if !sha512 && !slices.ContainsFunc(signers, func(signer string) bool { return signer != "" }) {
		return nil
	}
	var hasSHA512, hasSignature bool
	var supported []string
	if err := query.QueryRow(ctx, `SELECT capabilities @> '{"isoSha512":true}', capabilities @> '{"isoPublisherSignature":true}',
		COALESCE(capabilities->'isoPublisherSigners', '[]'::jsonb)
		FROM host_connections WHERE id=$1 AND organization_id=$2`, host, org).Scan(&hasSHA512, &hasSignature, &supported); err != nil {
		return err
	}
	if sha512 && !hasSHA512 {
		return media.Error{Code: "iso_sha512_unavailable"}
	}
	if hasSignature && len(supported) == 0 {
		// The first signature-capable agents verified Alpine media.
		supported = []string{media.AlpineISOSigner}
	}
	for _, signer := range signers {
		if signer != "" && (!hasSignature || !slices.Contains(supported, signer)) {
			return media.Error{Code: "iso_signature_unavailable"}
		}
	}
	return nil
}

func publicISORequest(item ISOInput) (ISOPublicRequest, error) {
	source, err := url.Parse(item.URL)
	if err != nil {
		return ISOPublicRequest{}, err
	}
	return ISOPublicRequest{Name: item.Name, Source: source.Host, SHA256: item.SHA256, SHA512: item.SHA512, MiBPerSecond: item.MiBPerSecond,
		Temporary: item.Temporary, StorageID: item.StorageID, Signature: item.Signature, Catalog: item.Catalog}, nil
}

func (s *Service) saveSource(ctx context.Context, tx pgx.Tx, id string, request media.Request, created bool) error {
	var value []byte
	if request.Auth == nil {
		value = []byte(request.URL)
	} else {
		var err error
		value, err = json.Marshal(isoSource{URL: request.URL, Auth: request.Auth})
		if err != nil {
			return err
		}
	}
	defer clear(value)
	if !created {
		existing, err := s.source(ctx, tx, id)
		defer clear(existing)
		if err == nil && subtle.ConstantTimeCompare(existing, value) != 1 {
			err = ErrConflict
		}
		return err
	}
	ciphertext, err := s.vault.Seal("iso-job:"+id, value)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO iso_job_sources (job_id,ciphertext) VALUES ($1,$2)", id, ciphertext)
	return err
}

type rowQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// CheckExternalISOVisible guards catalog lookups and new jobs without invalidating existing attachments.
func CheckExternalISOVisible(ctx context.Context, query rowQueryer, org, host string, ref compute.ExternalISO) error {
	if !ref.Valid() || ref.Removable() {
		return nil
	}
	var hidden bool
	err := query.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM hidden_external_isos
		WHERE organization_id=$1 AND host_id=$2 AND revision=$3 AND store_id=$4 AND relative_path=$5)`,
		org, host, ref.Revision, ref.Store, ref.Path).Scan(&hidden)
	if err == nil && hidden {
		return agent.VMError{Code: "iso_library_hidden"}
	}
	return err
}

func (s *Service) source(ctx context.Context, query rowQueryer, id string) ([]byte, error) {
	var ciphertext []byte
	if err := query.QueryRow(ctx, "SELECT ciphertext FROM iso_job_sources WHERE job_id=$1", id).Scan(&ciphertext); err != nil {
		return nil, err
	}
	return s.vault.Open("iso-job:"+id, ciphertext)
}

func decodeISOSource(value []byte) (isoSource, error) {
	if len(value) != 0 && value[0] == '{' {
		var source isoSource
		err := json.Unmarshal(value, &source)
		return source, err
	}
	return isoSource{URL: string(value)}, nil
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
	if err := requireISOVerification(lookup, s.db, job.OrganizationID, job.HostID, request.SHA512 != "", request.Signature.ExpectedSigner()); err != nil {
		stopLookup()
		return media.Result{}, err
	}
	value, err := s.source(lookup, s.db, job.ID)
	stopLookup()
	if err != nil {
		return media.Result{}, err
	}
	source, err := decodeISOSource(value)
	clear(value)
	if err != nil {
		return media.Result{}, err
	}
	work, stop := context.WithCancel(ctx)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	result, err := s.downloadISO(work, job.OrganizationID, job.HostID, job.ID,
		media.Request{Name: request.Name, URL: source.URL, SHA256: request.SHA256, SHA512: request.SHA512, MiBPerSecond: request.MiBPerSecond,
			Temporary: request.Temporary, StorageID: request.StorageID, Auth: source.Auth, Signature: request.Signature},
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
	var payload any
	if progress != nil {
		payload = *progress
	}
	return s.saveProgress(ctx, id, lease, payload)
}

func (s *Service) saveProgress(ctx context.Context, id, lease string, payload any) error {
	query, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	change, err := s.db.Exec(query, `UPDATE jobs SET progress=COALESCE($3::jsonb,progress),lease_until=now()+interval '60 seconds'
		WHERE id=$1 AND lease_token=$2 AND status='running'`, id, lease, payload)
	if err == nil && change.RowsAffected() != 1 {
		return ErrConflict
	}
	return err
}
