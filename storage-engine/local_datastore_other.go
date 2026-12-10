//go:build !linux

package storage

import (
	"context"
	"os"
)

func LocalDatastoreReady() bool { return false }

func ObserveLocalDatastoreUsage() ([]LocalDatastoreUsage, error) { return nil, nil }

func ReadLocalDatastoreCandidates(context.Context) (ZFSPoolCandidates, error) {
	return ZFSPoolCandidates{}, ErrLocalDatastoreUnsupported
}

func ListLocalDatastores(context.Context) (LocalDatastoreInventory, error) {
	return LocalDatastoreInventory{}, ErrLocalDatastoreUnsupported
}

func DetachLocalDatastore(context.Context, string, string) error { return ErrLocalDatastoreUnsupported }

func CreateLocalDatastore(context.Context, string, LocalDatastorePlan) (LocalDatastoreFilesystem, error) {
	return LocalDatastoreFilesystem{}, ErrLocalDatastoreUnsupported
}

func ImportLocalDatastore(context.Context, string, LocalDatastorePlan, string) (LocalDatastoreFilesystem, error) {
	return LocalDatastoreFilesystem{}, ErrLocalDatastoreUnsupported
}

func VerifyLocalDatastoreSource(context.Context, string) error { return ErrLocalDatastoreUnsupported }

func GenerateLocalDatastoreUnits(string) error { return ErrLocalDatastoreUnsupported }

func LocalISOStores() ([]LocalISOStore, error)          { return nil, nil }
func EnsureLocalISOStore(context.Context, string) error { return ErrLocalISOStore }
func OpenLocalISOStore(string) (*os.File, error)        { return nil, ErrLocalISOStore }
func OpenLocalISOStoreForWrite(string) (*os.File, func(), error) {
	return nil, nil, ErrLocalISOStore
}
func VerifyLocalISOStoreSource(string) error { return ErrLocalISOStore }
