package compute

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

const (
	maxDefinitionBytes             = 32 * 1024
	DefinitionsDir                 = "/etc/bbhyper/vms"
	MediaDir                       = storage.ManagedMediaDirectory
	MediaCacheName                 = ".catalog"
	Version                        = 1
	ZFSVolumeVersion               = 2
	ClusterVersion                 = 3
	GuestPolicyVersion             = 4
	MultipleNetworkAdaptersVersion = 5
	DisconnectedDataDisksVersion   = 6
)

type Definition struct {
	LinkedTemplate            string                      `json:"linkedTemplate,omitempty"`
	Reservation               Reservation                 `json:"reservation,omitzero"`
	CloudInit                 CloudInit                   `json:"cloudInit,omitzero"`
	Version                   int                         `json:"version"`
	ID                        string                      `json:"id"`
	Name                      string                      `json:"name"`
	VCPUs                     uint                        `json:"vcpus"`
	CPUHotplugCapacity        uint                        `json:"cpuHotplugCapacity,omitempty"`
	CPUTopology               CPUTopology                 `json:"cpuTopology,omitzero"`
	CPUPolicy                 CPUPolicy                   `json:"cpuPolicy,omitzero"`
	StartPolicy               VMStartPolicy               `json:"startPolicy,omitzero"`
	MemoryMiB                 uint64                      `json:"memoryMiB"`
	MemoryBalloon             MemoryBalloon               `json:"memoryBalloon,omitzero"`
	MemoryHotplug             MemoryHotplug               `json:"memoryHotplug,omitzero"`
	DiskGiB                   uint64                      `json:"diskGiB"`
	SystemDiskStorageID       string                      `json:"systemDiskStorageId,omitempty"`
	DataDisks                 VMDataDisks                 `json:"dataDisks,omitzero"`
	DataDiskController        bool                        `json:"dataDiskController,omitempty"`
	ISO                       string                      `json:"iso,omitempty"`
	ISOStorageID              string                      `json:"isoStorageId,omitempty"`
	ExternalISO               ExternalISO                 `json:"externalISO,omitzero"`
	ISOSHA256                 string                      `json:"isoSha256,omitempty"`
	ISOTemporary              bool                        `json:"isoTemporary,omitempty"`
	FinishedInstallation      ISOAttachment               `json:"finishedInstallation,omitzero"`
	ISOCacheID                string                      `json:"isoCacheId,omitempty"`
	FinishedCacheID           string                      `json:"finishedCacheId,omitempty"`
	UbuntuAutoinstall         bool                        `json:"ubuntuAutoinstall,omitempty"`
	NetworkVLAN               uint16                      `json:"networkVlan,omitempty"`
	AdditionalNetworkAdapters VMAdditionalNetworkAdapters `json:"additionalNetworkAdapters,omitempty"`
	NetworkGeneration         string                      `json:"networkGeneration,omitempty"`
	NetworkHotplug            bool                        `json:"networkHotplug,omitempty"`
	NICModel                  VMNICModel                  `json:"nicModel,omitempty"`
	GuestPolicy               network.GuestPolicy         `json:"guestPolicy,omitzero"`
	NetworkEgressKBps         uint32                      `json:"networkEgressKBps,omitempty"`
	LastEditID                string                      `json:"lastEditId,omitempty"`
	LastDiskResizeID          string                      `json:"lastDiskResizeId,omitempty"`
	DiskLimits                DiskLimits                  `json:"diskLimits,omitzero"`
	LastDiskLimitsID          string                      `json:"lastDiskLimitsId,omitempty"`
	GuestFirmware             GuestFirmware               `json:"guestFirmware,omitzero"`
	BootOrder                 BootOrder                   `json:"bootOrder,omitempty"`
	Protection                VMProtection                `json:"protection,omitzero"`
	GuestAgentEnabled         bool                        `json:"guestAgentEnabled,omitempty"`
	NestedVirtualization      bool                        `json:"nestedVirtualization,omitempty"`
	ModernCPU                 bool                        `json:"modernCPU,omitempty"`
	DiskBus                   string                      `json:"diskBus,omitempty"`
	ImportedDisk              ImportedDisk                `json:"importedDisk,omitzero"`
	ZFSVolume                 storage.VMVolumeRef         `json:"zfsVolume,omitzero"`
	StoragePolicy             StoragePolicyAssignment     `json:"storagePolicy,omitzero"`
	StorageMove               StorageMoveReceipt          `json:"storageMove,omitzero"`
	FileStorageMove           StorageMoveReceipt          `json:"fileStorageMove,omitzero"`
	Incoming                  RolloutMove                 `json:"incoming,omitzero"`
	RolloutDisk               string                      `json:"rolloutDisk,omitempty"`
	RolloutOperation          string                      `json:"rolloutOperation,omitempty"`
	Ownership                 cluster.Claim               `json:"ownership,omitzero"`
}

type VMProtection struct {
	Delete   bool `json:"delete"`
	Shutdown bool `json:"shutdown"`
}

type ISOAttachment struct {
	Name      string      `json:"name"`
	SHA256    string      `json:"sha256,omitempty"`
	Temporary bool        `json:"temporary,omitempty"`
	StorageID string      `json:"storageId,omitempty"`
	External  ExternalISO `json:"external,omitzero"`
}

func (a ISOAttachment) Valid() bool {
	if a.External != (ExternalISO{}) {
		return a.Name == "" && a.SHA256 == "" && !a.Temporary && a.StorageID == "" && a.External.Valid()
	}
	return ValidMediaName(a.Name) && (a.StorageID == "" || ValidID(a.StorageID)) &&
		((a.SHA256 == "" && !a.Temporary) || ValidMediaDigest(a.SHA256))
}

func (d Definition) AttachedISO() ISOAttachment {
	return ISOAttachment{Name: d.ISO, SHA256: d.ISOSHA256, Temporary: d.ISOTemporary, StorageID: d.ISOStorageID, External: d.ExternalISO}
}

var (
	ErrVMOwnership   = errors.New("the cluster did not authorize this host to operate the VM")
	validID          = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	validMediaName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,250}\.[iI][sS][oO]$`)
	validMediaDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func ValidID(id string) bool { return validID.MatchString(id) }

func ValidMediaName(name string) bool { return validMediaName.MatchString(name) }

func ValidMediaDigest(value string) bool { return validMediaDigest.MatchString(value) }

func NewID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func (d Definition) Clustered() bool {
	return d.Version == ClusterVersion ||
		(d.Version == GuestPolicyVersion || d.Version == MultipleNetworkAdaptersVersion) && d.Ownership != (cluster.Claim{})
}

func (d *Definition) SetGuestPolicy(policy network.GuestPolicy) {
	d.GuestPolicy = policy
	if d.Version == MultipleNetworkAdaptersVersion || d.Version == DisconnectedDataDisksVersion {
		return
	}
	if policy != (network.GuestPolicy{}) {
		d.Version = GuestPolicyVersion
		return
	}
	if d.Version == GuestPolicyVersion {
		switch {
		case d.Clustered():
			d.Version = ClusterVersion
		case d.ZFSVolume != (storage.VMVolumeRef{}):
			d.Version = ZFSVolumeVersion
		default:
			d.Version = Version
		}
	}
}

func (d Definition) Validate() error {
	if d.CloudInit != (CloudInit{}) {
		if _, err := d.CloudInit.profile(); err != nil || d.UbuntuAutoinstall || (d.CloudInit.Address != "" && d.NetworkVLAN == 0) {
			return errors.New("invalid VM cloud-init settings")
		}
	}
	clustered := d.Clustered()
	if d.LinkedTemplate != "" && (!ValidID(d.LinkedTemplate) || clustered || d.ZFSVolume.Valid() || d.SystemDiskStorageID != "") {
		return errors.New("linked disks require local template storage")
	}
	protected := d.GuestPolicy != (network.GuestPolicy{})
	multipleAdapters := d.Version == MultipleNetworkAdaptersVersion
	disconnectedDisks := d.Version == DisconnectedDataDisksVersion
	if (d.Version != Version && d.Version != ZFSVolumeVersion && d.Version != ClusterVersion && d.Version != GuestPolicyVersion && !multipleAdapters && !disconnectedDisks) || !ValidID(d.ID) || (d.LastEditID != "" && !ValidID(d.LastEditID)) ||
		(d.LastDiskResizeID != "" && !ValidID(d.LastDiskResizeID)) ||
		(d.LastDiskLimitsID != "" && !ValidID(d.LastDiskLimitsID)) {
		return errors.New("invalid VM identifier or definition version")
	}
	if (!multipleAdapters && !disconnectedDisks && (d.Version == GuestPolicyVersion) != protected) || !d.GuestPolicy.Valid() {
		return errors.New("invalid VM guest network policy")
	}
	if (!disconnectedDisks && multipleAdapters != (d.AdditionalNetworkAdapters != "")) || !d.AdditionalNetworkAdapters.Valid() {
		return errors.New("invalid additional VM network adapters")
	}
	if (clustered && (!d.Ownership.Valid() || d.Ownership.VM.ID != d.ID)) || (!clustered && d.Ownership != (cluster.Claim{})) {
		return errors.New("invalid cluster ownership claim")
	}
	if d.Incoming != (RolloutMove{}) && (!clustered || d.Incoming.Phase != "standby" || !d.Incoming.Valid() || d.Ownership != d.Incoming.Move.Previous || d.ZFSVolume.Valid() || d.Incoming.Received) {
		return ErrFailoverDefinition
	}
	if (d.RolloutDisk != "" || d.RolloutOperation != "") && (!clustered || d.ZFSVolume.Valid() || !ValidMediaDigest(d.RolloutDisk) || !ValidID(d.RolloutOperation) || d.Ownership.Generation < 2) {
		return ErrFailoverStorage
	}
	if strings.TrimSpace(d.Name) == "" || len(d.Name) > 160 || strings.IndexFunc(d.Name, unicode.IsControl) != -1 {
		return errors.New("invalid VM name")
	}
	if d.VCPUs == 0 || d.MemoryMiB == 0 || d.MemoryMiB > math.MaxInt64>>20 ||
		!ValidDiskGiB(d.DiskGiB) {
		return errors.New("invalid VM CPU, RAM or disk configuration")
	}
	if !d.ValidCPUTopology() {
		return errors.New("the VM CPU topology must match its configured vCPU capacity")
	}
	if !d.MemoryBalloon.Valid(d.MemoryMiB) {
		return errors.New("invalid VM dynamic memory range")
	}
	if !d.MemoryHotplug.Valid(d.MemoryMiB) {
		return errors.New("invalid VM memory hotplug layout")
	}
	if disconnectedDisks != d.DataDisks.hasDisconnected() || !d.DataDisks.Valid(d.ID) || d.DataDisks != (VMDataDisks{}) && !d.DataDiskController ||
		d.DataDiskController && d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{}) {
		return ErrVMDataDiskConflict
	}
	if clustered && d.DataDisks != (VMDataDisks{}) {
		return ErrVMDataDiskLocalOnly
	}
	if !d.CPUPolicy.Valid(d.VCPUs) {
		return errors.New("invalid VM CPU resource policy")
	}
	if !d.GuestFirmware.Valid() || (d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{}) && d.GuestFirmware.NeedsHostSupport()) {
		return errors.New("invalid VM firmware configuration")
	}
	if !d.StartPolicy.Valid() || slices.Contains(d.StartPolicy.Dependencies.IDs(), d.ID) {
		return errors.New("invalid VM host-start policy")
	}
	if !d.BootOrder.Valid() {
		return errors.New("invalid VM boot order")
	}
	if d.DiskBus != "" && d.DiskBus != DiskBusVirtIO && d.DiskBus != DiskBusSATA {
		return errors.New("invalid VM disk controller")
	}
	if d.ImportedDisk != (ImportedDisk{}) {
		minimum := d.ImportedDisk.sizeGiB()
		if !d.ImportedDisk.valid() || d.UbuntuAutoinstall || d.DiskGiB < minimum ||
			(d.LastDiskResizeID == "" && d.DiskGiB != minimum) {
			return errors.New("invalid imported system disk")
		}
	}
	hasZFSVolume := d.ZFSVolume != (storage.VMVolumeRef{})
	if d.SystemDiskStorageID != "" && (!ValidID(d.SystemDiskStorageID) || hasZFSVolume || clustered) {
		return ErrMountedSystemDisk
	}
	if (!clustered && !protected && !multipleAdapters && !disconnectedDisks && (d.Version == ZFSVolumeVersion) != hasZFSVolume) ||
		(hasZFSVolume && (!d.ZFSVolume.Valid() || !storage.ValidVMVolumeSize(d.SystemDiskBytes()))) {
		return errors.New("invalid OpenZFS system disk")
	}
	if d.StoragePolicy != (StoragePolicyAssignment{}) && (!hasZFSVolume || !d.StoragePolicy.Valid()) {
		return errors.New("invalid VM storage policy assignment")
	}
	if d.StorageMove != (StorageMoveReceipt{}) && (!hasZFSVolume || !d.StorageMove.valid(d.ZFSVolume)) {
		return errors.New("invalid VM storage move receipt")
	}
	if d.FileStorageMove != (StorageMoveReceipt{}) && !d.FileStorageMove.matchesFileDefinition(d) {
		return errors.New("invalid file storage move receipt")
	}
	if d.NetworkVLAN > network.MaxVLAN ||
		(d.NetworkGeneration != "" && (d.NetworkVLAN == 0 || !network.ValidRevision(d.NetworkGeneration))) {
		return errors.New("invalid VM network VLAN")
	}
	if d.NetworkEgressKBps > network.MaxGuestEgressKBps {
		return errors.New("invalid VM network rate")
	}
	if !d.NICModel.Valid() {
		return errors.New("invalid VM network adapter model")
	}
	attachment := d.AttachedISO()
	if attachment != (ISOAttachment{}) && !attachment.Valid() {
		return errors.New("invalid BBHyper ISO reference")
	}
	if d.FinishedInstallation != (ISOAttachment{}) &&
		(!d.FinishedInstallation.Valid() || attachment != (ISOAttachment{})) {
		return errors.New("invalid completed installation")
	}
	if (d.ISOCacheID != "" && (!d.ISOTemporary || !ValidID(d.ISOCacheID))) ||
		(d.FinishedCacheID != "" && (!d.FinishedInstallation.Temporary || !ValidID(d.FinishedCacheID))) {
		return errors.New("invalid installation cache identity")
	}
	if d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{}) &&
		(!ubuntuServerISO.MatchString(d.ISO) || !ValidMediaDigest(d.ISOSHA256) || d.MemoryMiB < 3072 || d.DiskGiB < 12) {
		return errors.New("Ubuntu Autoinstall requires a SHA256-verified Ubuntu Server 24.04 ISO, 3072 MiB RAM and 12 GiB disk")
	}
	if !d.DiskLimits.Valid() || (d.DiskLimits != (DiskLimits{}) && d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{})) {
		return errors.New("invalid VM disk I/O limits")
	}
	return nil
}

func (d Definition) SystemDiskBytes() uint64 {
	if d.ImportedDisk.VirtualBytes != 0 && d.LastDiskResizeID == "" {
		return d.ImportedDisk.VirtualBytes
	}
	return d.DiskGiB << 30
}

func (d Definition) systemDiskIdentity() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("bbhyper-system-disk/v1/"+d.ID+"/"+d.SystemDiskStorageID)))
}

// Revision identifies the full definition, including mutations by older paths such as ISO ejection.
func (d Definition) Revision() string {
	body, _ := json.Marshal(d)
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func CommitEdit(dir string, d Definition) error {
	return writeDefinition(dir, d, true)
}

// ISOFile finds the attached media in its managed store.
func (d Definition) ISOFile(directory string) (string, error) {
	if d.ExternalISO != (ExternalISO{}) {
		return "", errors.New("an external ISO must be opened through its registered store")
	}
	if d.ISO == "" {
		return "", nil
	}
	if d.ISOStorageID != "" {
		store, err := storage.OpenLocalISOStore(d.ISOStorageID)
		if err != nil {
			return "", err
		}
		defer store.Close()
	}
	path, err := d.AttachedISO().path(directory)
	if err != nil {
		return "", errors.New("invalid ISO reference")
	}
	if d.ISOTemporary {
		info, err := os.Lstat(filepath.Dir(path))
		if err != nil || !info.IsDir() {
			return "", errors.New("managed ISO cache is unavailable")
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", errors.New("managed ISO is missing or is not a regular file")
	}
	return path, nil
}

func (a ISOAttachment) path(directory string) (string, error) {
	if !a.Valid() {
		return "", errors.New("invalid ISO reference")
	}
	if a.External != (ExternalISO{}) {
		return externalISODevicePath, nil
	}
	if a.StorageID != "" {
		directory = storage.ManagedISOStorePath(a.StorageID)
	}
	if a.Temporary {
		return filepath.Join(directory, MediaCacheName, a.SHA256+".iso"), nil
	}
	return filepath.Join(directory, a.Name), nil
}

func Save(dir string, d Definition) error {
	return writeDefinition(dir, d, false)
}

// RecordInstallationFinished updates boot configuration after the node confirms ejection.
// The agent serializes this operation with VM creation.
func RecordInstallationFinished(dir string, d Definition) error {
	d.FinishedInstallation = d.AttachedISO()
	if !d.FinishedInstallation.Valid() {
		return errors.New("no installation ISO to record")
	}
	d.FinishedCacheID = d.ISOCacheID
	d.ISO, d.ISOSHA256, d.ISOTemporary, d.ISOCacheID = "", "", false, ""
	d.ISOStorageID = ""
	d.ExternalISO = ExternalISO{}
	return writeDefinition(dir, d, true)
}

func writeDefinition(dir string, d Definition, replace bool) error {
	if dir == DefinitionsDir && !replace {
		if err := checkHostAffinity(d.ID); err != nil {
			return err
		}
	}
	if err := d.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if retired, err := DefinitionRetired(dir, d.ID); err != nil {
		return err
	} else if retired {
		return ErrVMRetired
	}
	body, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if len(body)+1 > maxDefinitionBytes {
		return errors.New("VM definition is too large")
	}
	temp, err := os.CreateTemp(dir, ".vm-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(0644); err != nil {
		return err
	}
	if _, err := temp.Write(append(body, '\n')); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	destination := filepath.Join(dir, d.ID+".json")
	if !replace {
		if err := os.Link(temp.Name(), destination); err != nil {
			return err
		}
	} else if err := os.Rename(temp.Name(), destination); err != nil {
		return err
	}
	return SyncDefinitions(dir)
}

// SyncDefinitions flushes the directory entry before acknowledging a definition update.
func SyncDefinitions(dir string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer folder.Close()
	return folder.Sync()
}

func Load(dir, id string) (Definition, error) {
	if !ValidID(id) {
		return Definition{}, errors.New("invalid VM identifier")
	}
	path := filepath.Join(dir, id+".json")
	info, err := os.Lstat(path)
	if err != nil {
		return Definition{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxDefinitionBytes {
		return Definition{}, errors.New("invalid VM definition file")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return Definition{}, err
	}
	return decodeDefinition(body, id)
}

func decodeDefinition(body []byte, id string) (Definition, error) {
	var d Definition
	if err := json.Unmarshal(body, &d); err != nil {
		return Definition{}, errors.New("unreadable VM definition")
	}
	if err := d.Validate(); err != nil {
		return Definition{}, err
	}
	if d.ID != id {
		return Definition{}, errors.New("VM definition does not match its filename")
	}
	return d, nil
}

func List(dir string) ([]Definition, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Definition{}, nil
	}
	if err != nil {
		return nil, err
	}
	definitions := make([]Definition, 0, len(entries))
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !ValidID(id) || entry.Name() == id {
			continue
		}
		definition, err := Load(dir, id)
		if err != nil {
			return nil, fmt.Errorf("load VM %s: %w", id, err)
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}
