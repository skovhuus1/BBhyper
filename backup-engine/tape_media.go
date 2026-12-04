package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"regexp"
	"time"
)

const (
	tapeBlockSize   = 64 << 10
	tapeMagic       = "BBHTAPE1"
	tapeVolumeBlock = byte(1)
	tapePointBlock  = byte(2)
	tapeHeaderBytes = len(tapeMagic) + 1 + 4 + sha256.Size
)

var (
	ErrTapeMedia        = errors.New("invalid or unrecognized BBHyper tape media")
	ErrTapeVolumeNeeded = errors.New("the selected BBHyper tape volume is not loaded")
	tapeVolumeLabel     = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,31}$`)
)

type TapeDrive struct {
	ID             string `json:"id"`
	Path           string `json:"path"`
	Model          string `json:"model,omitempty"`
	Loaded         bool   `json:"loaded"`
	WriteProtected bool   `json:"writeProtected"`
	Busy           bool   `json:"busy"`
}

type TapeChanger struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Model string `json:"model,omitempty"`
}

type TapeChangerBinding struct {
	ID          string `json:"id"`
	DriveNumber uint32 `json:"driveNumber"`
}

func (b TapeChangerBinding) valid() bool {
	return digestPattern.MatchString(b.ID) && b.DriveNumber < 1024
}

type TapeRepositoryRegistration struct {
	RepositoryID     string              `json:"repositoryId"`
	Name             string              `json:"name"`
	DriveID          string              `json:"driveId"`
	RecoveryIdentity string              `json:"recoveryIdentity"`
	Changer          *TapeChangerBinding `json:"changer,omitempty"`
}

func (request TapeRepositoryRegistration) Valid() bool {
	return ValidID(request.RepositoryID) && validRepositoryName(request.Name) &&
		digestPattern.MatchString(request.DriveID) && len(request.RecoveryIdentity) > 0 && len(request.RecoveryIdentity) <= 1024 &&
		(request.Changer == nil || request.Changer.valid())
}

type TapeVolumeCommand struct {
	RepositoryID string `json:"repositoryId"`
	Action       string `json:"action"`
	VolumeID     string `json:"volumeId,omitempty"`
	Label        string `json:"label,omitempty"`
	Capacity     uint64 `json:"capacityBytes,omitempty"`
	ConfirmBlank bool   `json:"confirmBlank,omitempty"`
}

func (command TapeVolumeCommand) Valid() bool {
	if !ValidID(command.RepositoryID) {
		return false
	}
	switch command.Action {
	case "label":
		return ValidID(command.VolumeID) && tapeVolumeLabel.MatchString(command.Label) && validTapeCapacity(command.Capacity) && command.ConfirmBlank
	case "load":
		return ValidID(command.VolumeID) && command.Label == "" && command.Capacity == 0 && !command.ConfirmBlank
	case "eject", "import":
		return command.VolumeID == "" && command.Label == "" && command.Capacity == 0 && !command.ConfirmBlank
	default:
		return false
	}
}

type TapeCatalogVolume struct {
	TapeVolume
	Closed     bool   `json:"closed"`
	UsedBytes  uint64 `json:"usedBytes"`
	PointCount uint32 `json:"pointCount"`
}

type TapeCatalogPoint struct {
	ID             string    `json:"id"`
	Volume         string    `json:"volume"`
	ManifestSHA256 string    `json:"manifestSha256"`
	Bytes          uint64    `json:"bytes"`
	CreatedAt      time.Time `json:"createdAt"`
}

type TapeCatalogPage struct {
	DriveID      string              `json:"driveId"`
	Changer      *TapeChangerBinding `json:"changer,omitempty"`
	ActiveVolume string              `json:"activeVolume,omitempty"`
	Volumes      []TapeCatalogVolume `json:"volumes"`
	Points       []TapeCatalogPoint  `json:"points"`
	NextOffset   *int                `json:"nextOffset,omitempty"`
}

type TapeVolumeResult struct {
	Volume     TapeVolume `json:"volume"`
	PointCount uint32     `json:"pointCount"`
}

type TapeVolumeStatus struct {
	State     string            `json:"state"`
	Receipt   *TapeVolumeResult `json:"receipt,omitempty"`
	ErrorCode string            `json:"errorCode,omitempty"`
}

func (status TapeVolumeStatus) Valid(input TapeVolumeCommand) bool {
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		return status.Receipt == nil && TapeVolumeFailure(status.ErrorCode)
	case "completed":
		if status.Receipt == nil || status.ErrorCode != "" || !input.Valid() {
			return false
		}
		volume := status.Receipt.Volume
		return volume.valid() && volume.SetID == input.RepositoryID && status.Receipt.PointCount <= 32767 &&
			(input.Action != "label" || volume.ID == input.VolumeID && volume.Label == input.Label && volume.Capacity == input.Capacity) &&
			(input.Action != "load" || volume.ID == input.VolumeID)
	default:
		return false
	}
}

func TapeVolumeFailure(code string) bool {
	switch code {
	case "backup_tape_load_volume", "backup_tape_write_protected", "backup_tape_capacity", "backup_tape_media",
		"backup_tape_drive_unavailable", "backup_catalog_integrity", "backup_tape_operation_failed":
		return true
	default:
		return false
	}
}

type TapeVolume struct {
	SetID     string    `json:"setId"`
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Sequence  uint32    `json:"sequence"`
	CreatedAt time.Time `json:"createdAt"`
	Capacity  uint64    `json:"capacityBytes,omitempty"`
}

func (volume TapeVolume) valid() bool {
	return ValidID(volume.SetID) && ValidID(volume.ID) && tapeVolumeLabel.MatchString(volume.Label) &&
		volume.Sequence > 0 && volume.Sequence <= 65535 && !volume.CreatedAt.IsZero() && validTapeCapacity(volume.Capacity)
}

func validTapeCapacity(bytes uint64) bool { return bytes == 0 || bytes >= 1<<30 && bytes <= 1<<60 }

type tapePointRecord struct {
	SetID          string    `json:"setId"`
	VolumeID       string    `json:"volumeId"`
	File           uint32    `json:"file"`
	PointID        string    `json:"pointId"`
	ManifestSHA256 string    `json:"manifestSha256"`
	ArchiveSHA256  string    `json:"archiveSha256"`
	Bytes          uint64    `json:"bytes"`
	CreatedAt      time.Time `json:"createdAt"`
}

func (record tapePointRecord) valid() bool {
	return ValidID(record.SetID) && ValidID(record.VolumeID) && ValidID(record.PointID) &&
		digestPattern.MatchString(record.ManifestSHA256) && digestPattern.MatchString(record.ArchiveSHA256) &&
		record.File > 0 && record.File <= 32767 && record.Bytes > 0 && record.Bytes <= 1<<60 && !record.CreatedAt.IsZero()
}

func (record tapePointRecord) occupiedBytes() uint64 {
	return tapeBlockSize * (1 + (record.Bytes+tapeBlockSize-1)/tapeBlockSize)
}

func writeTapeVolume(writer io.Writer, volume TapeVolume) error {
	if !volume.valid() {
		return ErrTapeMedia
	}
	return writeTapeHeader(writer, tapeVolumeBlock, volume)
}

func readTapeVolume(reader io.Reader) (TapeVolume, error) {
	var volume TapeVolume
	if err := readTapeHeader(reader, tapeVolumeBlock, &volume); err != nil {
		return TapeVolume{}, err
	}
	if !volume.valid() {
		return TapeVolume{}, ErrTapeMedia
	}
	return volume, nil
}

func readTapePointRecord(reader io.Reader) (tapePointRecord, error) {
	var record tapePointRecord
	if err := readTapeHeader(reader, tapePointBlock, &record); err != nil {
		return tapePointRecord{}, err
	}
	if !record.valid() {
		return tapePointRecord{}, ErrTapeMedia
	}
	return record, nil
}

func writeTapeHeader(writer io.Writer, kind byte, value any) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 16<<10 {
		return errors.Join(ErrTapeMedia, err)
	}
	var block [tapeBlockSize]byte
	copy(block[:], tapeMagic)
	block[len(tapeMagic)] = kind
	binary.BigEndian.PutUint32(block[len(tapeMagic)+1:], uint32(len(raw)))
	digest := sha256.Sum256(raw)
	copy(block[tapeHeaderBytes-sha256.Size:], digest[:])
	copy(block[tapeHeaderBytes:], raw)
	return writeTapeBlock(writer, block[:])
}

func readTapeHeader(reader io.Reader, kind byte, value any) error {
	var block [tapeBlockSize]byte
	if _, err := io.ReadFull(reader, block[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(block[len(tapeMagic)+1:])
	if string(block[:len(tapeMagic)]) != tapeMagic || block[len(tapeMagic)] != kind || size == 0 || size > 16<<10 {
		return ErrTapeMedia
	}
	raw := block[tapeHeaderBytes : tapeHeaderBytes+int(size)]
	digest := sha256.Sum256(raw)
	if !bytes.Equal(block[tapeHeaderBytes-sha256.Size:tapeHeaderBytes], digest[:]) ||
		!zeroTapePadding(block[tapeHeaderBytes+len(raw):]) {
		return ErrTapeMedia
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil || decoder.Decode(new(any)) != io.EOF {
		return ErrTapeMedia
	}
	return nil
}

func writeTapePoint(ctx context.Context, writer io.Writer, record tapePointRecord, archive io.Reader) error {
	if !record.valid() {
		return ErrTapeMedia
	}
	if err := writeTapeHeader(writer, tapePointBlock, record); err != nil {
		return err
	}
	var block [tapeBlockSize]byte
	digest := sha256.New()
	for remaining := record.Bytes; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := min(remaining, tapeBlockSize)
		data := block[:length]
		if _, err := io.ReadFull(archive, data); err != nil {
			return errors.Join(ErrTapeMedia, err)
		}
		digest.Write(data)
		clear(block[length:])
		if err := writeTapeBlock(writer, block[:]); err != nil {
			return err
		}
		remaining -= length
	}
	if hex.EncodeToString(digest.Sum(nil)) != record.ArchiveSHA256 {
		return ErrIntegrity
	}
	var surplus [1]byte
	if n, err := archive.Read(surplus[:]); n != 0 || err != io.EOF {
		return errors.Join(ErrIntegrity, err)
	}
	return nil
}

func writeTapeBlock(writer io.Writer, block []byte) error {
	n, err := writer.Write(block)
	if err == nil && n != len(block) {
		return io.ErrShortWrite
	}
	return err
}

type tapePayload struct {
	ctx       context.Context
	reader    io.Reader
	digest    hash.Hash
	expected  string
	remaining uint64
	block     [tapeBlockSize]byte
	occupied  []byte
	finished  bool
	failure   error
}

func readTapePayload(ctx context.Context, reader io.Reader, record tapePointRecord) *tapePayload {
	return &tapePayload{ctx: ctx, reader: reader, digest: sha256.New(), expected: record.ArchiveSHA256, remaining: record.Bytes}
}

func (p *tapePayload) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if p.failure != nil {
		return 0, p.failure
	}
	if p.finished {
		return 0, io.EOF
	}
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p.occupied) == 0 {
		if err := p.readBlock(); err != nil {
			return 0, err
		}
	}
	n := copy(dst, p.occupied)
	p.occupied = p.occupied[n:]
	return n, nil
}

func (p *tapePayload) readBlock() error {
	if p.remaining == 0 {
		n, err := p.reader.Read(p.block[:])
		if n != 0 || err != io.EOF || hex.EncodeToString(p.digest.Sum(nil)) != p.expected {
			p.failure = errors.Join(ErrIntegrity, err)
			return p.failure
		}
		p.finished = true
		return io.EOF
	}
	if _, err := io.ReadFull(p.reader, p.block[:]); err != nil {
		p.failure = errors.Join(ErrIntegrity, err)
		return p.failure
	}
	length := min(p.remaining, tapeBlockSize)
	if !zeroTapePadding(p.block[length:]) {
		p.failure = ErrIntegrity
		return p.failure
	}
	p.occupied = p.block[:length]
	p.digest.Write(p.occupied)
	p.remaining -= length
	return nil
}

func zeroTapePadding(data []byte) bool {
	for _, value := range data {
		if value != 0 {
			return false
		}
	}
	return true
}
