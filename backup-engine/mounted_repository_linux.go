package backup

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

type mountedRepositoryKind string

const (
	mountedNFS mountedRepositoryKind = "nfs"
	mountedSMB mountedRepositoryKind = "smb"
)

var mountedRepositoryKinds = [...]mountedRepositoryKind{mountedNFS, mountedSMB}

func (k mountedRepositoryKind) suffix() string { return "." + string(k) + ".json" }

func (k mountedRepositoryKind) marker() string { return ".bbhyper-" + string(k) + "-v1" }

var ErrBackupMount = errors.New("the configured backup mount is unavailable or has changed")

type mountedRepositoryProfile struct {
	kind                      mountedRepositoryKind
	ID                        string `json:"id"`
	Name                      string `json:"name"`
	MountPath                 string `json:"mountPath"`
	Source                    string `json:"source"`
	Version                   string `json:"version"`
	Security                  string `json:"security"`
	IdentityFile              string `json:"identityFile"`
	Subdirectory              string `json:"subdirectory,omitempty"`
	AllowUnencryptedTransport bool   `json:"allowUnencryptedTransport,omitempty"`
	ManagedMount              bool   `json:"managedMount,omitempty"`
}

func (p mountedRepositoryProfile) valid() bool {
	if !ValidID(p.ID) || !validRepositoryName(p.Name) || p.MountPath == "/" || !validConfigPath(p.MountPath) ||
		!validConfigPath(p.IdentityFile) || len(p.Source) > 4096 || strings.IndexFunc(p.Source, unicode.IsControl) >= 0 {
		return false
	}
	if p.ManagedMount && !p.validManagedNFS() {
		return false
	}
	switch p.kind {
	case mountedNFS:
		host, export, found := strings.Cut(p.Source, ":/")
		return found && host != "" && export == strings.TrimSpace(export) &&
			(p.Version == "4.1" || p.Version == "4.2") && slices.Contains([]string{"sys", "krb5", "krb5i", "krb5p"}, p.Security) &&
			p.Subdirectory == "" && !p.AllowUnencryptedTransport
	case mountedSMB:
		unc, found := strings.CutPrefix(p.Source, "//")
		host, share, valid := strings.Cut(unc, "/")
		return found && valid && host != "" && strings.IndexFunc(host, unicode.IsSpace) == -1 &&
			!strings.ContainsAny(host, `\,=;?#`) && validSMBPath(share) && !strings.Contains(share, "/") &&
			slices.Contains([]string{"3.0", "3.02", "3.1.1"}, p.Version) &&
			slices.Contains([]string{"ntlmssp", "ntlmsspi", "krb5", "krb5i"}, p.Security) &&
			(p.Subdirectory == "" || validSMBPath(p.Subdirectory))
	default:
		return false
	}
}

func validSMBPath(value string) bool {
	if len(value) > 2048 || value == "." || !fs.ValidPath(value) || strings.ContainsAny(value, `\:*?"<>|`) ||
		strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment != strings.TrimSpace(segment) || strings.HasSuffix(segment, ".") {
			return false
		}
	}
	return true
}

func readMountedProfile(raw []byte, kind mountedRepositoryKind) (mountedRepositoryProfile, error) {
	profile := mountedRepositoryProfile{kind: kind}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF || !profile.valid() {
		return mountedRepositoryProfile{}, ErrBackupMount
	}
	return profile, nil
}

func loadMountedProfile(root *os.Root, id string, kind mountedRepositoryKind) (mountedRepositoryProfile, error) {
	if !ValidID(id) {
		return mountedRepositoryProfile{}, ErrBackupMount
	}
	raw, err := readMetadata(root, id+kind.suffix(), 24<<10)
	if err != nil {
		return mountedRepositoryProfile{}, err
	}
	profile, err := readMountedProfile(raw, kind)
	if err != nil || profile.ID != id {
		return mountedRepositoryProfile{}, ErrBackupMount
	}
	return profile, nil
}

var mountInfoEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func (p mountedRepositoryProfile) checkMount(mountID uint64, allowReadOnly bool) error {
	return p.checkMountTable("/proc/self/mountinfo", mountID, allowReadOnly)
}

func (p mountedRepositoryProfile) checkCatalogMount() error {
	if p.ManagedMount {
		// The agent can have a private view of the host mount tree.
		return p.checkMountTable("/proc/1/mountinfo", 0, false)
	}
	return p.checkMount(0, false)
}

func (p mountedRepositoryProfile) checkMountTable(path string, mountID uint64, allowReadOnly bool) error {
	table, err := os.Open(path)
	if err != nil {
		return err
	}
	defer table.Close()
	return p.matchMount(table, mountID, allowReadOnly)
}

func (p mountedRepositoryProfile) matchMount(table io.Reader, mountID uint64, allowReadOnly bool) error {
	scanner := bufio.NewScanner(table)
	scanner.Buffer(make([]byte, 4096), 128<<10)
	matches := 0
	for scanner.Scan() {
		before, after, found := strings.Cut(scanner.Text(), " - ")
		mount := strings.Fields(before)
		if !found || len(mount) < 6 || mountInfoEscapes.Replace(mount[4]) != p.MountPath {
			continue
		}
		matches++
		filesystem := strings.Fields(after)
		if len(filesystem) != 3 || (mountID != 0 && mount[0] != strconv.FormatUint(mountID, 10)) ||
			mountInfoEscapes.Replace(filesystem[1]) != p.Source ||
			mountInfoEscapes.Replace(mount[3]) != "/" {
			return ErrBackupMount
		}
		options := strings.Split(mount[5], ",")
		if !validMountAccess(options, allowReadOnly) {
			return ErrBackupMount
		}
		for _, required := range []string{"nodev", "nosuid", "noexec"} {
			if !slices.Contains(options, required) {
				return ErrBackupMount
			}
		}
		super := strings.Split(filesystem[2], ",")
		if !p.matchesFilesystem(filesystem[0], super, allowReadOnly) {
			return ErrBackupMount
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if matches != 1 {
		return ErrBackupMount
	}
	return nil
}

func validMountAccess(options []string, allowReadOnly bool) bool {
	return slices.Contains(options, "rw") || (allowReadOnly && slices.Contains(options, "ro"))
}

func (p mountedRepositoryProfile) matchesFilesystem(filesystem string, options []string, allowReadOnly bool) bool {
	if !validMountAccess(options, allowReadOnly) || !slices.Contains(options, "vers="+p.Version) || !slices.Contains(options, "sec="+p.Security) {
		return false
	}
	switch p.kind {
	case mountedNFS:
		return (filesystem == "nfs4" || filesystem == "nfs") && slices.Contains(options, "hard")
	case mountedSMB:
		return (filesystem == "cifs" || filesystem == "smb3") &&
			(slices.Contains(options, "cache=strict") || slices.Contains(options, "cache=none")) &&
			slices.Contains(options, "nodfs") && !slices.Contains(options, "nostrictsync") &&
			!slices.Contains(options, "multiuser") && !slices.Contains(options, "noperm") &&
			(p.AllowUnencryptedTransport || slices.Contains(options, "seal"))
	default:
		return false
	}
}

type mountedRepository struct {
	ctx      context.Context
	dir      *os.File
	identity *age.X25519Identity
	profile  mountedRepositoryProfile
}

func openMountedRepository(ctx context.Context, profile mountedRepositoryProfile, allowReadOnly bool) (*mountedRepository, error) {
	identity, err := readOffsiteIdentity(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	repository, err := openMountedRepositoryDirectory(ctx, profile, allowReadOnly)
	if err != nil {
		return nil, err
	}
	repository.identity = identity
	return repository, nil
}

func openMountedRepositoryDirectory(ctx context.Context, profile mountedRepositoryProfile, allowReadOnly bool) (*mountedRepository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := profile.checkMount(0, allowReadOnly); err != nil {
		return nil, err
	}
	fd, err := unix.Open(profile.MountPath, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupMount, err)
	}
	dir := os.NewFile(uintptr(fd), profile.MountPath)
	var opened unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_STATX_DONT_SYNC, unix.STATX_MNT_ID, &opened); err != nil ||
		opened.Mask&unix.STATX_MNT_ID == 0 || opened.Mnt_id == 0 {
		dir.Close()
		return nil, ErrBackupMount
	}
	if err := profile.checkMount(opened.Mnt_id, allowReadOnly); err != nil {
		dir.Close()
		return nil, err
	}
	if profile.Subdirectory != "" {
		subdirectory, err := unix.Openat2(fd, profile.Subdirectory, &unix.OpenHow{
			Flags:   unix.O_DIRECTORY | unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
		})
		dir.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: open share subdirectory: %w", ErrBackupMount, err)
		}
		dir = os.NewFile(uintptr(subdirectory), profile.Subdirectory)
	}
	return &mountedRepository{ctx: ctx, dir: dir, profile: profile}, nil
}

func (r *mountedRepository) close() { r.dir.Close() }

func (r *mountedRepository) recipient() age.Recipient { return r.identity.Recipient() }

func (r *mountedRepository) checkDestination() error {
	_, err := r.statfs()
	return err
}

func (r *mountedRepository) statfs() (unix.Statfs_t, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(r.dir.Fd()), &stat); err != nil {
		return stat, err
	}
	magic := int64(unix.NFS_SUPER_MAGIC)
	if r.profile.kind == mountedSMB {
		magic = unix.SMB2_SUPER_MAGIC
	}
	if int64(stat.Type) != magic || stat.Flags&unix.ST_RDONLY != 0 {
		return stat, ErrBackupMount
	}
	return stat, nil
}

func (r *mountedRepository) openFile(name string) (*os.File, error) {
	fd, err := unix.Openat(int(r.dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("%w: invalid backup repository file: %v", ErrIntegrity, err)
	}
	return file, nil
}

func (r *mountedRepository) checkMarker(create bool) error {
	want := r.profile.ID + "\n"
	marker := r.profile.kind.marker()
	verify := func(name string) error { return r.verifyMetadata(name, want) }
	if err := verify(marker); !errors.Is(err, os.ErrNotExist) || !create {
		if err != nil {
			return fmt.Errorf("%w: repository identity: %w", ErrManagedRepository, err)
		}
		return nil
	}
	err := r.publish(marker, 0, writeMountedMetadata(want), verify)
	if errors.Is(err, os.ErrExist) {
		return verify(marker)
	}
	return err
}

func (r *mountedRepository) verifyMetadata(name, want string) error {
	file, err := r.openFile(name)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(len(want)+1)))
	if err != nil {
		return err
	}
	if string(data) != want {
		return ErrManagedRepository
	}
	return nil
}

func writeMountedMetadata(value string) func(io.Writer) error {
	return func(output io.Writer) error {
		_, err := io.WriteString(output, value)
		return err
	}
}

func (r *mountedRepository) publish(name string, _ uint64, write func(io.Writer) error, verify func(string) error) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	var random [16]byte
	rand.Read(random[:])
	staging := fmt.Sprintf(".partial-%x", random)
	parent := int(r.dir.Fd())
	fd, err := unix.Openat(parent, staging, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), staging)
	defer unix.Unlinkat(parent, staging, 0)
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := verify(staging); err != nil {
		return err
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	// LINK publishes the verified inode and fails if another writer already published this name.
	if err := unix.Linkat(parent, staging, parent, name, 0); err != nil {
		return err
	}
	err = r.dir.Sync()
	if r.profile.kind == mountedSMB && errors.Is(err, unix.EINVAL) {
		// The CIFS client can omit directory fsync. The file FLUSH and the server's link response have both succeeded.
		return nil
	}
	return err
}

func (r *mountedRepository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	file, err := r.openFile(name)
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	return readOffsiteArchive(r.ctx, file, r.identity, input.PointID, input.ManifestSHA256, stage)
}

type MountedRepositoryTest struct {
	CapacityBytes uint64 `json:"capacityBytes"`
	FreeBytes     uint64 `json:"freeBytes"`
}

func (r *mountedRepository) test() (MountedRepositoryTest, error) {
	stat, err := r.statfs()
	if err != nil {
		return MountedRepositoryTest{}, err
	}
	var random [16]byte
	rand.Read(random[:])
	name := fmt.Sprintf(".bbhyper-probe-%x", random)
	data := name + "\n"
	verify := func(staging string) error { return r.verifyMetadata(staging, data) }
	if err := r.publish(name, 0, writeMountedMetadata(data), verify); err != nil {
		return MountedRepositoryTest{}, fmt.Errorf("%w: %w", ErrMountPublication, err)
	}
	err = r.testExistingName(name, verify)
	removeErr := unix.Unlinkat(int(r.dir.Fd()), name, 0)
	if err := errors.Join(err, removeErr); err != nil {
		return MountedRepositoryTest{}, fmt.Errorf("%w: %w", ErrMountPublication, err)
	}
	return MountedRepositoryTest{CapacityBytes: stat.Blocks * uint64(stat.Bsize), FreeBytes: stat.Bavail * uint64(stat.Bsize)}, nil
}

func (r *mountedRepository) testExistingName(name string, verify func(string) error) error {
	if err := verify(name); err != nil {
		return err
	}
	other := name + "-other"
	verifyOther := func(staging string) error { return r.verifyMetadata(staging, other) }
	if err := r.publish(name, 0, writeMountedMetadata(other), verifyOther); !errors.Is(err, os.ErrExist) {
		return errors.Join(ErrMountPublication, err)
	}
	return verify(name)
}

func ConfigureManagedMountedRepository(ctx context.Context, protocol, filename string, register bool) (MountedRepositoryTest, error) {
	raw, err := readPrivateConfig(filename, 24<<10)
	if err != nil {
		return MountedRepositoryTest{}, err
	}
	profile, err := readMountedProfile(raw, mountedRepositoryKind(protocol))
	if err != nil {
		return MountedRepositoryTest{}, err
	}
	return configureMountedRepository(ctx, ManagedRepositoriesDir, profile, register)
}

func configureMountedRepository(ctx context.Context, config string, profile mountedRepositoryProfile, register bool) (MountedRepositoryTest, error) {
	remote, err := openMountedRepository(ctx, profile, false)
	if err != nil {
		return MountedRepositoryTest{}, err
	}
	defer remote.close()
	if err := remote.checkMarker(false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return MountedRepositoryTest{}, err
	}
	if !register {
		return remote.test()
	}
	return publishMountedRepository(config, profile, remote, nil)
}

func publishMountedRepository(config string, profile mountedRepositoryProfile, remote *mountedRepository, prepare func(*Repository) error) (MountedRepositoryTest, error) {
	if err := os.MkdirAll(config, 0700); err != nil {
		return MountedRepositoryTest{}, err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return MountedRepositoryTest{}, err
	}
	defer registry.Close()
	if err := unix.Flock(int(registry.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return MountedRepositoryTest{}, err
	}
	suffix := profile.kind.suffix()
	if err := checkRepositoryIDAvailable(registry.root, profile.ID, suffix); err != nil {
		return MountedRepositoryTest{}, err
	}
	original, err := loadMountedProfile(registry.root, profile.ID, profile.kind)
	if (err != nil && !errors.Is(err, os.ErrNotExist)) || (err == nil && original != profile) {
		return MountedRepositoryTest{}, errors.Join(ErrManagedRepository, err)
	}
	result, err := remote.test()
	if err != nil {
		return MountedRepositoryTest{}, err
	}
	if prepare != nil {
		if err := prepare(registry); err != nil {
			return MountedRepositoryTest{}, err
		}
	}
	if err := remote.checkMarker(true); err != nil {
		return MountedRepositoryTest{}, err
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return MountedRepositoryTest{}, err
	}
	return result, publishMatchingMetadata(registry, profile.ID+suffix, data)
}
