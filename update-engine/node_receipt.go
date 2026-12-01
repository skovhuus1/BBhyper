package update

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

const (
	offlineUpdateMarker = "etc/bbhyper/.offline-update"
	offlineReceiptFile  = "etc/bbhyper/.last-offline-update"
)

// NodeInstallReceipt identifies the approved transaction committed to disk.
type NodeInstallReceipt struct {
	PlanID          string `json:"planId"`
	ManifestID      string `json:"manifestId"`
	Channel         string `json:"channel"`
	PreviousVersion string `json:"previousVersion"`
	Version         string `json:"version"`
}

func (r NodeInstallReceipt) Valid() bool {
	return ValidID(r.PlanID) && ValidID(r.ManifestID) && ValidChannel(r.Channel) &&
		(Policy{InstalledVersion: r.PreviousVersion, Channel: r.Channel}).check(Manifest{Version: r.Version, Channel: r.Channel}) == nil
}

func readNodeInstallReceipt(root *os.Root) (*NodeInstallReceipt, error) {
	info, err := root.Lstat(offlineReceiptFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	uid, gid := nodeOwner(info)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || uid != 0 || gid != 0 {
		return nil, errors.New("node update receipt is not a private root file")
	}
	data, err := readMetadata(root, offlineReceiptFile, 1024)
	if err != nil {
		return nil, err
	}
	var receipt NodeInstallReceipt
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&receipt) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || !receipt.Valid() {
		return nil, errors.New("invalid node update receipt")
	}
	return &receipt, nil
}

// BootedNodeInstall reports a committed update when the running agent and
// system version match its receipt and the offline startup guard is clear.
func BootedNodeInstall(root *os.Root, version string) (*NodeInstallReceipt, error) {
	if _, err := root.Lstat(offlineUpdateMarker); err == nil {
		return nil, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	receipt, err := readNodeInstallReceipt(root)
	if err != nil || receipt == nil || receipt.Version != version {
		return nil, err
	}
	data, err := readMetadata(root, versionPath, 256)
	if err != nil || string(data) != "BBHyper "+version+"\n" {
		return nil, err
	}
	return receipt, nil
}
