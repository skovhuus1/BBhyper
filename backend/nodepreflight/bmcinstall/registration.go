package bmcinstall

import (
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/nodejoin"
	"virtualization-platform/backend/nodepreflight/redfish"
)

var ErrRegistrationMedia = errors.New("authenticated BMC registration media is unavailable")

type registrationMedia struct {
	Origin     string `json:"origin"`
	Code       string `json:"code"`
	Credential string `json:"credential"`
}

func RegistrationMediaPath(launchID string) string {
	return "/api/v1/bmc-installer-media/" + launchID + "/registration.img"
}

func (s *Service) prepareRegistration(ctx context.Context, tx pgx.Tx, actor auth.User, id string,
	target inventory.ManagedJoinTarget, origin, trust string) error {
	code, err := s.inventory.PrepareManagedBMCCode(ctx, tx, actor, id, target, origin, trust)
	if err != nil {
		return err
	}
	credential, err := nodejoin.RandomSecret()
	if err != nil {
		return err
	}
	plain, err := json.Marshal(registrationMedia{Origin: origin, Code: code, Credential: credential})
	if err != nil {
		return err
	}
	defer clear(plain)
	sealed, err := s.vault.Seal("bmc-registration:"+id, plain)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE managed_node_joins SET registration_media=$2 WHERE launch_id=$1", id, sealed)
	return err
}

func (s *Service) registrationMedia(ctx context.Context, id string) (registrationMedia, time.Time, error) {
	var sealed []byte
	var issued time.Time
	err := s.db.QueryRow(ctx, `SELECT j.registration_media,j.issued_at FROM managed_node_joins j
		JOIN bmc_installer_launches l ON l.id=j.launch_id
		WHERE j.launch_id=$1 AND j.registration_media IS NOT NULL AND j.expires_at>now() AND j.grant_digest IS NOT NULL
		AND l.registration_slot<>'' AND ((l.status='running' AND (l.credential_expiry>now() OR l.power_requested_at IS NOT NULL))
		OR l.status IN ('started','needs_check'))`, id).Scan(&sealed, &issued)
	if errors.Is(err, pgx.ErrNoRows) {
		return registrationMedia{}, issued, ErrRegistrationMedia
	}
	if err != nil {
		return registrationMedia{}, issued, err
	}
	plain, err := s.vault.Open("bmc-registration:"+id, sealed)
	if err != nil {
		return registrationMedia{}, issued, err
	}
	defer clear(plain)
	var media registrationMedia
	if err := json.Unmarshal(plain, &media); err != nil {
		return registrationMedia{}, issued, ErrRegistrationMedia
	}
	return media, issued, nil
}

func (s *Service) ReadRegistrationImage(ctx context.Context, id, user, password string) ([]byte, time.Time, error) {
	if !agent.ValidID(id) || user != redfish.RegistrationMediaUser {
		return nil, time.Time{}, ErrRegistrationMedia
	}
	if _, ok := nodejoin.SecretDigest(password); !ok {
		return nil, time.Time{}, ErrRegistrationMedia
	}
	media, issued, err := s.registrationMedia(ctx, id)
	if err != nil {
		return nil, time.Time{}, err
	}
	if subtle.ConstantTimeCompare([]byte(password), []byte(media.Credential)) != 1 || len(media.Code) == 0 || len(media.Code) > 1200 {
		return nil, time.Time{}, ErrRegistrationMedia
	}
	return registrationImage(media.Code), issued, nil
}

// registrationImage writes a fixed FAT12 volume with one read-only 8.3 file.
// The standard 1.44 MiB layout avoids shelling out or writing the code to disk.
func registrationImage(code string) []byte {
	const (
		sector  = 512
		sectors = 2880
		fat     = 9
		root    = 1 + 2*fat
		data    = root + 14
	)
	disk := make([]byte, sectors*sector)
	disk[0], disk[1], disk[2] = 0xeb, 0x3c, 0x90
	copy(disk[3:11], "BBHYPER ")
	binary.LittleEndian.PutUint16(disk[11:13], sector)
	disk[13] = 1 // Sectors per cluster.
	binary.LittleEndian.PutUint16(disk[14:16], 1)
	disk[16] = 2 // Number of FATs.
	binary.LittleEndian.PutUint16(disk[17:19], 224)
	binary.LittleEndian.PutUint16(disk[19:21], sectors)
	disk[21] = 0xf0
	binary.LittleEndian.PutUint16(disk[22:24], fat)
	binary.LittleEndian.PutUint16(disk[24:26], 18)
	binary.LittleEndian.PutUint16(disk[26:28], 2)
	disk[38] = 0x29
	copy(disk[43:54], "BBHJOIN    ")
	copy(disk[54:62], "FAT12   ")
	disk[510], disk[511] = 0x55, 0xaa
	allocation := disk[sector : (1+fat)*sector]
	copy(allocation, []byte{0xf0, 0xff, 0xff})
	clusters := (len(code) + sector - 1) / sector
	for i := 2; i < 2+clusters; i++ {
		next := uint16(i + 1)
		if i == 1+clusters {
			next = 0xfff
		}
		offset := i + i/2
		if i%2 == 0 {
			allocation[offset] = byte(next)
			allocation[offset+1] = allocation[offset+1]&0xf0 | byte(next>>8)
		} else {
			allocation[offset] = allocation[offset]&0x0f | byte(next<<4)
			allocation[offset+1] = byte(next >> 4)
		}
	}
	copy(disk[(1+fat)*sector:root*sector], allocation)
	directory := disk[root*sector : data*sector]
	copy(directory[:11], "BBHJOIN    ")
	directory[11] = 0x08 // Volume label.
	file := directory[32:64]
	copy(file[:11], "BBHJOIN KEY")
	file[11] = 0x01
	binary.LittleEndian.PutUint16(file[24:26], 0x21) // 1980-01-01.
	binary.LittleEndian.PutUint16(file[26:28], 2)
	binary.LittleEndian.PutUint32(file[28:32], uint32(len(code)))
	copy(disk[data*sector:], code)
	return disk
}
