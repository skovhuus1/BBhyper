package jobs

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

type PeerISOCopy func(context.Context, string, string, string, string, agent.PeerISOSource, func(string, int64) error, func(media.Progress) error) (media.Result, error)

func (s *Service) SubmitVMWithPeerISO(ctx context.Context, actor auth.User, host, id string, vm agent.VMRequest, source agent.PeerISOSource) (Job, error) {
	vm.Name = strings.TrimSpace(vm.Name)
	if !agent.ValidID(host) || !source.Valid() || source.HostID == host || vm.ISO != "" || vm.ExternalISO != (compute.ExternalISO{}) ||
		vm.ISOSHA256 != "" || vm.ISOTemporary || vm.ISOCacheID != "" || vm.UbuntuProfile != nil ||
		vm.StoragePlacement != nil || vm.ISOStorageID != "" || !vm.Valid(id) {
		return Job{}, ErrInvalid
	}
	name := path.Base(source.File.Path)
	if !compute.ValidMediaName(name) {
		name = "peer-" + source.File.Revision[:16] + ".iso"
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := requireHost(ctx, tx, actor.OrganizationID, source.HostID); err != nil {
			return err
		}
		if err := LockMediaSubmissions(ctx, tx, host, source.HostID); err != nil {
			return err
		}
		if err := bindVMPortGroup(ctx, tx, host, id, CreateVMWithMedia, &vm); err != nil {
			return err
		}
		if err := bindVMStoragePolicy(ctx, tx, actor, host, id, CreateVMWithMedia, &vm); err != nil {
			return err
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, host, id, CreateVMWithMedia, CatalogVMRequest{
			VMRequest: vm, Peer: &source,
			Installation: ISOPublicRequest{Name: name, Source: source.HostID, StorageID: source.DestinationStorageID, Temporary: true},
		})
		if err != nil || !created {
			return err
		}
		if err := requireVMPlacement(ctx, tx, host, vm); err != nil {
			return err
		}
		if err := requireISOStore(ctx, tx, host, source.DestinationStorageID); err != nil {
			return err
		}
		if err := CheckExternalISOVisible(ctx, tx, actor.OrganizationID, source.HostID, source.File); err != nil {
			return err
		}
		var supported bool
		err = tx.QueryRow(ctx, `SELECT destination.agent_id<>provider.agent_id
			AND destination.capabilities @> '{"vmCreate":true,"isoPeer":true,"isoImport":true}'::jsonb
			AND provider.capabilities @> '{"isoLibrary":true,"isoPeer":true}'::jsonb
			FROM host_connections destination, host_connections provider WHERE destination.id=$1 AND provider.id=$2`, host, source.HostID).Scan(&supported)
		if err == nil && (!supported || s.copyPeerISO == nil) {
			return agent.VMError{Code: "iso_peer_unavailable"}
		}
		return err
	})
	return job, err
}

func (s *Service) transferPeerISO(ctx context.Context, job Job, lease string, request CatalogVMRequest) (media.Result, error) {
	if s.copyPeerISO == nil || request.Peer == nil || !request.Peer.Valid() || !compute.ValidMediaName(request.Installation.Name) ||
		request.Peer.DestinationStorageID != request.Installation.StorageID {
		return media.Result{}, agent.VMError{Code: "iso_peer_unavailable"}
	}
	work, stop := context.WithCancel(ctx)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	var reservation *media.Result
	result, err := s.copyPeerISO(work, job.OrganizationID, job.HostID, job.ID, request.Installation.Name, *request.Peer,
		func(digest string, size int64) error {
			if !media.ValidChecksum(digest) || size < 17*2048 || size%2048 != 0 {
				return agent.ErrProtocol
			}
			if prior := job.InstallationMedia; prior != nil &&
				(prior.SHA256 != digest || prior.Bytes != size || prior.StorageID != request.Installation.StorageID) {
				return agent.VMError{Code: "vm_iso_changed"}
			}
			reservation = &media.Result{Name: request.Installation.Name, SHA256: digest, Bytes: size, StorageID: request.Installation.StorageID, Policy: media.Temporary}
			return s.reservePeerISO(work, job, lease, *reservation)
		}, func(progress media.Progress) error { return s.jobProgress(work, job.ID, lease, &progress) })
	stop()
	<-heartbeat
	if err == nil && (reservation == nil || result.Name != reservation.Name || result.SHA256 != reservation.SHA256 ||
		result.Bytes != reservation.Bytes || result.StorageID != reservation.StorageID) {
		return media.Result{}, agent.ErrProtocol
	}
	return result, err
}

func (s *Service) reservePeerISO(ctx context.Context, job Job, lease string, reservation media.Result) error {
	record, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return pgx.BeginFunc(record, s.db, func(tx pgx.Tx) error {
		if err := LockMediaSubmissions(record, tx, job.HostID); err != nil {
			return err
		}
		change, err := tx.Exec(record, `UPDATE jobs SET installation_media=$3,lease_until=now()+interval '60 seconds'
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, reservation)
		if err == nil && change.RowsAffected() != 1 {
			return ErrConflict
		}
		return err
	})
}
