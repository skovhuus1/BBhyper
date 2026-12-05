package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

type bmcStartRecord struct {
	Origin        string `json:"origin"`
	System        string `json:"system"`
	UUID          string `json:"uuid"`
	Slot          string `json:"slot"`
	Image         string `json:"image"`
	Version       string `json:"version"`
	ReleaseCommit string `json:"releaseCommit"`
	SHA256        string `json:"sha256"`
}

func readBMCStartRecord(path string) (*bmcStartRecord, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("the Redfish start record is not a readable regular file")
	}
	body, err := boundedFile(path, 8192)
	var record bmcStartRecord
	if err != nil || json.Unmarshal(body, &record) != nil || record.Slot == "" {
		return nil, errors.New("the Redfish start record is incomplete; inspect the physical system before another start")
	}
	return &record, nil
}

func createBMCStartRecord(path string, record bmcStartRecord) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("a start is already recorded; repeat the command to observe the physical system")
	}
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(file).Encode(record)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(encodeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("cannot persist the Redfish start record: %w", err)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func writeBMCStart(encoder *json.Encoder, record bmcStartRecord, power string, reused bool) error {
	return encoder.Encode(struct {
		bmcStartRecord
		PowerState   string `json:"powerState"`
		ReusedRecord bool   `json:"reusedRecord"`
	}{record, power, reused})
}
