//go:build !linux

package backup

import "context"

func ListTapeDrives(context.Context) ([]TapeDrive, error) { return nil, ErrTapeMedia }

func ListTapeChangers() ([]TapeChanger, error) { return nil, ErrTapeMedia }

func RegisterTapeRepository(context.Context, TapeRepositoryRegistration) error { return ErrTapeMedia }

func OpenTapeCatalogPage(string, int, int) (TapeCatalogPage, error) {
	return TapeCatalogPage{}, ErrTapeMedia
}

func RunTapeVolumeCommand(context.Context, TapeVolumeCommand) (TapeVolumeResult, error) {
	return TapeVolumeResult{}, ErrTapeMedia
}
