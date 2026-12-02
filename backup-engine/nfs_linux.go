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
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

const nfsProfileSuffix = ".nfs.json"
const nfsRepositoryMarker = ".bbhyper-nfs-v1"

var ErrNFSMount = errors.New("the configured writable NFSv4 mount is unavailable or has changed")
var ErrNFSStorage = errors.New("the NFS export failed the durable publication test")

type nfsRepositoryProfile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MountPath    string `json:"mountPath"`
	Source       string `json:"source"`
	Version      string `json:"version"`
	Security     string `json:"security"`
	IdentityFile string `json:"identityFile"`
}

func (p nfsRepositoryProfile) valid() bool {
	host, export, found := strings.Cut(p.Source, ":/")
	return ValidID(p.ID) && validRepositoryName(p.Name) && p.MountPath != "/" && validConfigPath(p.MountPath) &&
		validConfigPath(p.IdentityFile) && found && host != "" && export == strings.TrimSpace(export) &&
		len(p.Source) <= 4096 && strings.IndexFunc(p.Source, unicode.IsControl) < 0 &&
		(p.Version == "4.1" || p.Version == "4.2") && slices.Contains([]string{"sys", "krb5", "krb5i", "krb5p"}, p.Security)
}

func readNFSProfile(raw []byte) (nfsRepositoryProfile, error) {
	var profile nfsRepositoryProfile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF || !profile.valid() {
		return nfsRepositoryProfile{}, ErrNFSMount
	}
	return profile, nil
}

func loadNFSProfile(root *os.Root, id string) (nfsRepositoryProfile, error) {
	if !ValidID(id) {
		return nfsRepositoryProfile{}, ErrNFSMount
	}
	raw, err := readMetadata(root, id+nfsProfileSuffix, 24<<10)
	if err != nil {
		return nfsRepositoryProfile{}, err
	}
	profile, err := readNFSProfile(raw)
	if err != nil || profile.ID != id {
		return nfsRepositoryProfile{}, ErrNFSMount
	}
	return profile, nil
}

var mountInfoEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func (p nfsRepositoryProfile) checkMount(mountID uint64) error {
	table, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	defer table.Close()
	return p.matchMount(table, mountID)
}

func (p nfsRepositoryProfile) matchMount(table io.Reader, mountID uint64) error {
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
			(filesystem[0] != "nfs4" && filesystem[0] != "nfs") || mountInfoEscapes.Replace(filesystem[1]) != p.Source ||
			mountInfoEscapes.Replace(mount[3]) != "/" {
			return ErrNFSMount
		}
		options := strings.Split(mount[5], ",")
		for _, required := range []string{"rw", "nodev", "nosuid", "noexec"} {
			if !slices.Contains(options, required) {
				return ErrNFSMount
			}
		}
		super := strings.Split(filesystem[2], ",")
		for _, required := range []string{"rw", "hard", "vers=" + p.Version, "sec=" + p.Security} {
			if !slices.Contains(super, required) {
				return ErrNFSMount
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if matches != 1 {
		return ErrNFSMount
	}
	return nil
}

type nfsRepository struct {
	ctx      context.Context
	dir      *os.File
	identity *age.X25519Identity
	profile  nfsRepositoryProfile
}

func openNFSRepository(ctx context.Context, profile nfsRepositoryProfile) (*nfsRepository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := profile.checkMount(0); err != nil {
		return nil, err
	}
	identity, err := readOffsiteIdentity(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(profile.MountPath, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNFSMount, err)
	}
	dir := os.NewFile(uintptr(fd), profile.MountPath)
	var opened unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_STATX_DONT_SYNC, unix.STATX_MNT_ID, &opened); err != nil ||
		opened.Mask&unix.STATX_MNT_ID == 0 || opened.Mnt_id == 0 {
		dir.Close()
		return nil, ErrNFSMount
	}
	if err := profile.checkMount(opened.Mnt_id); err != nil {
		dir.Close()
		return nil, err
	}
	return &nfsRepository{ctx: ctx, dir: dir, profile: profile, identity: identity}, nil
}

func (r *nfsRepository) close() { r.dir.Close() }

func (r *nfsRepository) recipient() age.Recipient { return r.identity.Recipient() }

func (r *nfsRepository) checkDestination() error {
	_, err := r.statfs()
	return err
}

func (r *nfsRepository) statfs() (unix.Statfs_t, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(r.dir.Fd()), &stat); err != nil {
		return stat, err
	}
	if stat.Type != unix.NFS_SUPER_MAGIC || stat.Flags&unix.ST_RDONLY != 0 {
		return stat, ErrNFSMount
	}
	return stat, nil
}

func (r *nfsRepository) openFile(name string) (*os.File, error) {
	fd, err := unix.Openat(int(r.dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("%w: invalid NFS repository file: %v", ErrIntegrity, err)
	}
	return file, nil
}

func (r *nfsRepository) checkMarker(create bool) error {
	want := r.profile.ID + "\n"
	verify := func(name string) error { return r.verifyMetadata(name, want) }
	if err := verify(nfsRepositoryMarker); !errors.Is(err, os.ErrNotExist) || !create {
		if err != nil {
			return fmt.Errorf("%w: repository identity: %w", ErrManagedRepository, err)
		}
		return nil
	}
	err := r.publish(nfsRepositoryMarker, writeNFSMetadata(want), verify)
	if errors.Is(err, os.ErrExist) {
		return verify(nfsRepositoryMarker)
	}
	return err
}

func (r *nfsRepository) verifyMetadata(name, want string) error {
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

func writeNFSMetadata(value string) func(io.Writer) error {
	return func(output io.Writer) error {
		_, err := io.WriteString(output, value)
		return err
	}
}

func (r *nfsRepository) publish(name string, write func(io.Writer) error, verify func(string) error) error {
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
	return r.dir.Sync()
}

func (r *nfsRepository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	file, err := r.openFile(name)
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	return readOffsiteArchive(r.ctx, file, r.identity, input.PointID, input.ManifestSHA256, stage)
}

type NFSRepositoryTest struct {
	CapacityBytes uint64 `json:"capacityBytes"`
	FreeBytes     uint64 `json:"freeBytes"`
}

func (r *nfsRepository) test() (NFSRepositoryTest, error) {
	stat, err := r.statfs()
	if err != nil {
		return NFSRepositoryTest{}, err
	}
	var random [16]byte
	rand.Read(random[:])
	name := fmt.Sprintf(".bbhyper-probe-%x", random)
	data := name + "\n"
	verify := func(staging string) error { return r.verifyMetadata(staging, data) }
	if err := r.publish(name, writeNFSMetadata(data), verify); err != nil {
		return NFSRepositoryTest{}, fmt.Errorf("%w: %w", ErrNFSStorage, err)
	}
	err = r.testExistingName(name, verify)
	removeErr := unix.Unlinkat(int(r.dir.Fd()), name, 0)
	if err := errors.Join(err, removeErr); err != nil {
		return NFSRepositoryTest{}, fmt.Errorf("%w: %w", ErrNFSStorage, err)
	}
	return NFSRepositoryTest{CapacityBytes: stat.Blocks * uint64(stat.Bsize), FreeBytes: stat.Bavail * uint64(stat.Bsize)}, nil
}

func (r *nfsRepository) testExistingName(name string, verify func(string) error) error {
	if err := verify(name); err != nil {
		return err
	}
	other := name + "-other"
	verifyOther := func(staging string) error { return r.verifyMetadata(staging, other) }
	if err := r.publish(name, writeNFSMetadata(other), verifyOther); !errors.Is(err, os.ErrExist) {
		return errors.Join(ErrNFSStorage, err)
	}
	return verify(name)
}

func ConfigureManagedNFSRepository(ctx context.Context, filename string, register bool) (NFSRepositoryTest, error) {
	raw, err := readPrivateConfig(filename, 24<<10)
	if err != nil {
		return NFSRepositoryTest{}, err
	}
	profile, err := readNFSProfile(raw)
	if err != nil {
		return NFSRepositoryTest{}, err
	}
	return configureNFSRepository(ctx, ManagedRepositoriesDir, profile, register)
}

func configureNFSRepository(ctx context.Context, config string, profile nfsRepositoryProfile, register bool) (NFSRepositoryTest, error) {
	if !profile.valid() {
		return NFSRepositoryTest{}, ErrNFSMount
	}
	remote, err := openNFSRepository(ctx, profile)
	if err != nil {
		return NFSRepositoryTest{}, err
	}
	defer remote.close()
	if err := remote.checkMarker(false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return NFSRepositoryTest{}, err
	}
	if !register {
		return remote.test()
	}
	if err := os.MkdirAll(config, 0700); err != nil {
		return NFSRepositoryTest{}, err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return NFSRepositoryTest{}, err
	}
	defer registry.Close()
	if err := unix.Flock(int(registry.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return NFSRepositoryTest{}, err
	}
	if err := checkRepositoryIDAvailable(registry.root, profile.ID, nfsProfileSuffix); err != nil {
		return NFSRepositoryTest{}, err
	}
	original, err := loadNFSProfile(registry.root, profile.ID)
	if (err != nil && !errors.Is(err, os.ErrNotExist)) || (err == nil && original != profile) {
		return NFSRepositoryTest{}, errors.Join(ErrManagedRepository, err)
	}
	result, err := remote.test()
	if err != nil {
		return NFSRepositoryTest{}, err
	}
	if err := remote.checkMarker(true); err != nil {
		return NFSRepositoryTest{}, err
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return NFSRepositoryTest{}, err
	}
	return result, publishMatchingMetadata(registry, profile.ID+nfsProfileSuffix, data)
}
