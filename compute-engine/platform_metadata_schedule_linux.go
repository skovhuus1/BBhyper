//go:build linux

package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/host-os"
)

const platformMetadataScheduleFile = "/etc/bbhyper/metadata-backup.json"

var platformMetadataUnitNames = []string{"bbh-platform-metadata.service", "bbh-platform-metadata.timer"}

type PlatformMetadataTransport string

const (
	PlatformMetadataLocal PlatformMetadataTransport = ""
	PlatformMetadataSFTP  PlatformMetadataTransport = "sftp"
	PlatformMetadataS3    PlatformMetadataTransport = "s3"
)

type platformMetadataSchedule struct {
	Repository string                    `json:"repository"`
	Recipient  string                    `json:"recipient"`
	Transport  PlatformMetadataTransport `json:"transport,omitempty"`
}

func ConfigureScheduledPlatformMetadata(ctx context.Context, repository string, transport PlatformMetadataTransport, recipient *age.X25519Recipient) error {
	if os.Geteuid() != 0 {
		return errors.New("configuring a platform metadata backup requires root")
	}
	if !ValidID(repository) || recipient == nil {
		return backup.ErrPlatformMetadataIntegrity
	}
	switch transport {
	case PlatformMetadataLocal:
		if err := backup.ValidateRegisteredPlatformMetadataTarget(ctx, repository); err != nil {
			return err
		}
	case PlatformMetadataSFTP:
		if err := backup.ValidateSFTPPlatformMetadataTarget(ctx, repository); err != nil {
			return err
		}
	case PlatformMetadataS3:
		if err := backup.ValidateS3PlatformMetadataTarget(ctx, repository); err != nil {
			return err
		}
	default:
		return backup.ErrPlatformMetadataIntegrity
	}

	schedule := platformMetadataSchedule{Repository: repository, Recipient: recipient.String(), Transport: transport}
	return WithDefinitionLock(ctx, filepath.Dir(platformMetadataScheduleFile), true, func() error {
		if err := installPlatformMetadataUnits("/"); err != nil {
			return err
		}
		if err := writePlatformMetadataSchedule(platformMetadataScheduleFile, schedule); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "enable", "--now", "bbh-platform-metadata.timer")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("activate platform metadata backups: %w: %s", err, output)
		}
		return nil
	})
}

func RunScheduledPlatformMetadata(ctx context.Context) (backup.RepositoryMetadataReceipt, error) {
	schedule, recipient, err := readPlatformMetadataSchedule(platformMetadataScheduleFile)
	if err != nil {
		return backup.RepositoryMetadataReceipt{}, err
	}
	switch schedule.Transport {
	case PlatformMetadataSFTP:
		return backup.CaptureSFTPPlatformMetadata(ctx, schedule.Repository, "", recipient)
	case PlatformMetadataS3:
		return backup.CaptureS3PlatformMetadata(ctx, schedule.Repository, "", recipient)
	default:
		return backup.CaptureScheduledPlatformMetadata(ctx, schedule.Repository, recipient, time.Now())
	}
}

func installPlatformMetadataUnits(root string) error {
	for _, unit := range platformMetadataUnitNames {
		relative := filepath.Join("etc/systemd/system", unit)
		data, err := hostos.PlatformMetadataUnits.ReadFile("rootfs/" + filepath.ToSlash(relative))
		if err != nil {
			return err
		}
		target := filepath.Join(root, relative)
		err = runtimeFile(target)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if err := installRuntimeFile(target, data, 0644); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			existing, err := os.ReadFile(target)
			if err != nil {
				return err
			}
			if !bytes.Equal(existing, data) {
				return fmt.Errorf("the installed platform metadata unit %s has local changes", unit)
			}
		}
	}
	return nil
}

func writePlatformMetadataSchedule(path string, schedule platformMetadataSchedule) error {
	if err := runtimeFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.Marshal(schedule)
	if err != nil {
		return err
	}
	return writeRuntimeFile(path, data, 0600, true)
}

func readPlatformMetadataSchedule(path string) (platformMetadataSchedule, *age.X25519Recipient, error) {
	var schedule platformMetadataSchedule
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return schedule, nil, err
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &info); err != nil {
		return schedule, nil, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Uid != 0 || info.Mode&0077 != 0 {
		return schedule, nil, errors.New("the platform metadata schedule must be a private root-owned regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return schedule, nil, err
	}
	if len(data) > 4096 || json.Unmarshal(data, &schedule) != nil || !ValidID(schedule.Repository) ||
		(schedule.Transport != PlatformMetadataLocal && schedule.Transport != PlatformMetadataSFTP && schedule.Transport != PlatformMetadataS3) {
		return platformMetadataSchedule{}, nil, backup.ErrPlatformMetadataIntegrity
	}
	recipient, err := age.ParseX25519Recipient(schedule.Recipient)
	if err != nil {
		return platformMetadataSchedule{}, nil, backup.ErrPlatformMetadataIntegrity
	}
	return schedule, recipient, nil
}
