//go:build !linux

package compute

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/cluster-engine"
)

func FenceLiveMigrationSource(context.Context, LiveMigrationVMRequest) (cluster.FenceProof, error) {
	return cluster.FenceProof{}, errors.New("live migration source fencing requires Linux")
}

func FenceLiveMigrationSourceWithDisk(context.Context, LiveMigrationDiskFence) (cluster.FenceProof, error) {
	return cluster.FenceProof{}, errors.New("live migration disk fencing requires Linux")
}

func ActivateLiveMigrationDestination(context.Context, LiveMigrationVMRequest) (LiveMigrationActivation, error) {
	return LiveMigrationActivation{}, errors.New("live migration destination activation requires Linux")
}

func PrepareLiveMigrationDestination(context.Context, LiveMigrationTarget) (LiveMigrationVMRequest, error) {
	return LiveMigrationVMRequest{}, errors.New("live migration preparation requires Linux")
}

func ReserveLiveMigrationDestinationDisk(context.Context, LiveMigrationDiskTarget) (LiveMigrationDiskReservation, error) {
	return LiveMigrationDiskReservation{}, errors.New("live migration disk reservation requires Linux")
}

func OfferLiveMigrationDisk(context.Context, LiveMigrationPeerPlan) (LiveMigrationDiskOffer, error) {
	return LiveMigrationDiskOffer{}, errors.New("live migration disk export requires Linux")
}

func ConnectLiveMigrationDisk(context.Context, LiveMigrationDiskConnection) (LiveMigrationDiskProgress, error) {
	return LiveMigrationDiskProgress{}, errors.New("live migration disk copy requires Linux")
}

func FinalizeLiveMigrationDisk(context.Context, LiveMigrationPeerPlan) (LiveMigrationDiskFinalization, error) {
	return LiveMigrationDiskFinalization{}, errors.New("live migration disk finalization requires Linux")
}

func PrepareLiveMigrationSource(context.Context, LiveMigrationPreparation) (LiveMigrationSource, error) {
	return LiveMigrationSource{}, errors.New("live migration source preparation requires Linux")
}

func InspectLiveMigrationSource(context.Context, LiveMigrationPreparation) (LiveMigrationSource, error) {
	return LiveMigrationSource{}, errors.New("live migration inspection requires Linux")
}

func InspectLiveMigrationDestination(context.Context, LiveMigrationTarget) error {
	return errors.New("live migration inspection requires Linux")
}

func InspectLiveMigrationDiskDestination(context.Context, LiveMigrationDiskTarget) error {
	return errors.New("live migration disk inspection requires Linux")
}

func PrepareLiveMigrationTLS(context.Context, LiveMigrationVMRequest, bool) (LiveMigrationTLSRequest, error) {
	return LiveMigrationTLSRequest{}, errors.New("live migration TLS preparation requires Linux")
}

func StartLiveMigrationStream(context.Context, LiveMigrationStream, *os.File) error {
	return errors.New("live migration streams require Linux")
}

func ListenLiveMigrationPeer(context.Context, LiveMigrationPeerPlan) (*LiveMigrationReceiver, error) {
	return nil, errors.New("live migration peers require Linux")
}

func (receiver *LiveMigrationReceiver) Attach(context.Context) error {
	return errors.New("live migration peers require Linux")
}

func ConnectLiveMigrationPeer(context.Context, LiveMigrationPeerPlan, LiveMigrationPeerOffer) error {
	return errors.New("live migration peers require Linux")
}

func DiscardLiveMigrationDestination(context.Context, LiveMigrationPreparation) error {
	return errors.New("discarding live migration preparation requires Linux")
}

func CancelLiveMigrationSource(context.Context, LiveMigrationVMRequest) error {
	return errors.New("cancelling live migration at the source requires Linux")
}

func CancelPreparedLiveMigrationSource(context.Context, LiveMigrationPreparation) error {
	return errors.New("live migration cancellation requires Linux")
}

func CheckLiveMigrationSourceReady(context.Context, LiveMigrationVMRequest) error {
	return errors.New("checking live migration source readiness requires Linux")
}

func ContinueLiveMigrationSource(context.Context, LiveMigrationVMRequest) error {
	return errors.New("continuing live migration at cutover requires Linux")
}
