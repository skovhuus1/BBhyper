package compute

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const recoveryDownloadRoot = "/var/cache/" + RecoveryDownloadCacheDirectory

func PrepareRecoveryDownload(ctx context.Context, input RecoveryDownloadRequest) (RecoveryDownload, error) {
	return prepareRecoveryDownload(ctx, recoveryDownloadRoot, input)
}

func prepareRecoveryDownload(ctx context.Context, directory string, input RecoveryDownloadRequest) (RecoveryDownload, error) {
	if !input.Valid() {
		return RecoveryDownload{}, ErrRecoveryAnalysisUnavailable
	}
	query := input.Query
	return stageRecoveryDownload(directory, input, func(target string) (RecoveredFile, error) {
		return recoveryQueryReader(ctx, query).recoverFile(ctx, query.Device, query.guestPath(), target)
	})
}

func stageRecoveryDownload(directory string, input RecoveryDownloadRequest, recover func(string) (RecoveredFile, error)) (RecoveryDownload, error) {
	if !input.Valid() || !trustedImportDir(directory) {
		return RecoveryDownload{}, os.ErrPermission
	}
	destination := filepath.Join(directory, input.ID)
	if err := os.Mkdir(destination, 0700); err != nil {
		return RecoveryDownload{}, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(destination)
		}
	}()
	result, err := recover(filepath.Join(destination, "file"))
	if err != nil {
		return RecoveryDownload{}, err
	}
	download := RecoveryDownload{ID: input.ID, Name: recoveryDownloadName(input.Query.guestPath()), RecoveredFile: result}
	if !download.Valid() {
		return RecoveryDownload{}, errors.New("invalid recovered file receipt")
	}
	if err := writePrivateJobRecord(destination, "receipt.json", download); err != nil {
		return RecoveryDownload{}, err
	}
	published = true
	return download, nil
}

func OpenRecoveryDownload(id string) (*os.File, RecoveryDownload, error) {
	return openRecoveryDownload(recoveryDownloadRoot, id)
}

func openRecoveryDownload(directory, id string) (*os.File, RecoveryDownload, error) {
	if !ValidID(id) || !trustedImportDir(directory) {
		return nil, RecoveryDownload{}, os.ErrNotExist
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, RecoveryDownload{}, err
	}
	defer root.Close()
	receipt, err := root.OpenFile(filepath.Join(id, "receipt.json"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, RecoveryDownload{}, err
	}
	defer receipt.Close()
	var download RecoveryDownload
	decoder := json.NewDecoder(io.LimitReader(receipt, 4096))
	if decoder.Decode(&download) != nil || decoder.Decode(new(any)) != io.EOF || !download.Valid() || download.ID != id {
		return nil, RecoveryDownload{}, errors.New("invalid recovered file receipt")
	}
	file, err := root.OpenFile(filepath.Join(id, "file"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, RecoveryDownload{}, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != download.Bytes || info.Mode().Perm() != 0600 {
		file.Close()
		return nil, RecoveryDownload{}, errors.New("invalid recovered file")
	}
	return file, download, nil
}
