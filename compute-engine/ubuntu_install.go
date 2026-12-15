package compute

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	UbuntuReady       = "ready"
	UbuntuInstalling  = "installing"
	UbuntuBooting     = "booting_installed_guest"
	UbuntuVerified    = "verified"
	UbuntuFailed      = "installer_failed"
	UbuntuGuestFailed = "guest_verification_failed"

	ubuntuAttempt     = "ubuntu-install.attempt"
	ubuntuInstall     = "ubuntu-install.receipt"
	ubuntuBoot        = "ubuntu-boot.receipt"
	ubuntuFailure     = "ubuntu-install.error"
	ubuntuBootFailure = "ubuntu-boot.error"
	ubuntuPort        = "org.bbhyper.install"
	xorriso           = "/usr/bin/xorriso"
)

// UbuntuInstallation reports receipts from the installer and the installed OS.
// The host-side proof is never returned through inventory or the public API.
func UbuntuInstallation(id string) (string, error) {
	if !ValidID(id) {
		return "", errors.New("invalid VM identifier")
	}
	credential, err := loadUbuntuCredential(ubuntuCredentialPath(UbuntuCredentialsDir, id))
	if err != nil {
		return "", err
	}
	return ubuntuProgress("/var/lib/bbhyper-guest-"+id, credential.Proof)
}

func UbuntuToolReady() bool {
	info, err := os.Stat(xorriso)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func QueueUbuntuStart(ctx context.Context, id string) error {
	if !ValidID(id) {
		return errors.New("invalid VM identifier")
	}
	command := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "start", "bbhyper-vm@"+id+".service")
	command.Stderr = os.Stderr
	return command.Run()
}

func UbuntuServiceFailed(ctx context.Context, id, phase string) (bool, error) {
	if !ValidID(id) {
		return false, errors.New("invalid VM identifier")
	}
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=ActiveState", "--value",
		"bbhyper-vm@"+id+".service").Output()
	if err != nil {
		return false, err
	}
	state := strings.TrimSpace(string(output))
	if state == "failed" {
		if reason := vmServiceStartError(ctx, "bbhyper-vm@"+id+".service"); reason != nil {
			return false, reason
		}
	}
	return state == "failed" || (state == "inactive" && phase != UbuntuReady), nil
}

func ubuntuProgress(state, proof string) (string, error) {
	attempted, err := readUbuntuReceipt(state, ubuntuAttempt, proof)
	if err != nil || !attempted {
		return UbuntuReady, err
	}
	failed, err := readUbuntuReceipt(state, ubuntuFailure, proof)
	if err != nil || failed {
		return UbuntuFailed, err
	}
	installed, err := readUbuntuReceipt(state, ubuntuInstall, proof)
	if err != nil || !installed {
		return UbuntuInstalling, err
	}
	failed, err = readUbuntuReceipt(state, ubuntuBootFailure, proof)
	if err != nil || failed {
		return UbuntuGuestFailed, err
	}
	booted, err := readUbuntuReceipt(state, ubuntuBoot, proof)
	if err != nil || !booted {
		return UbuntuBooting, err
	}
	return UbuntuVerified, nil
}

func readUbuntuReceipt(state, name, proof string) (bool, error) {
	path := filepath.Join(state, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(proof)) {
		return false, errors.New("invalid Ubuntu installation receipt")
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if string(actual) != proof {
		return false, errors.New("Ubuntu receipt belongs to a different installation")
	}
	return true, nil
}

func writeUbuntuReceipt(state, name, proof string) error {
	temp, err := os.CreateTemp(state, ".ubuntu-receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if _, err := io.WriteString(temp, proof); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Link(temp.Name(), filepath.Join(state, name)); err != nil {
		return err
	}
	dir, err := os.Open(state)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func launchUbuntu(ctx context.Context, d Definition, credential ubuntuCredentialData, state, runtime, media, acceleration string) error {
	native, err := openSingleSystemDisk(ctx, d)
	if err != nil {
		return err
	}
	var files []*os.File
	if native != nil {
		defer native.Close()
		files = append(files, native)
	}
	phase, err := ubuntuProgress(state, credential.Proof)
	if err != nil {
		return err
	}
	if phase == UbuntuInstalling || phase == UbuntuFailed || phase == UbuntuGuestFailed {
		return errors.New("Ubuntu installation already attempted; keep the existing disk and inspect the installer")
	}
	disk := filepath.Join(state, "disk.qcow2")
	if phase == UbuntuReady {
		if _, err := os.Lstat(disk); !errors.Is(err, os.ErrNotExist) {
			return errors.New("Ubuntu Autoinstall requires a new guest disk")
		}
		if err := bootUbuntuInstaller(ctx, d, credential, state, runtime, disk, media, acceleration, files...); err != nil {
			return err
		}
		phase, err = ubuntuProgress(state, credential.Proof)
		if err != nil {
			return err
		}
		if phase != UbuntuBooting {
			return errors.New("Ubuntu installer exited before sending an authenticated installation receipt")
		}
	}
	if native == nil {
		info, err := os.Lstat(disk)
		if err != nil || !info.Mode().IsRegular() || info.Size() < 4 {
			return errors.New("the installed Ubuntu disk is unavailable")
		}
	}
	args, err := qemuArguments(d, disk, filepath.Join(runtime, "qmp.sock"), "", acceleration)
	if err != nil {
		return err
	}
	if phase == UbuntuVerified {
		return runQEMU(ctx, args, files...)
	}
	return runUbuntuProof(ctx, args, state, runtime, ubuntuBoot, credential.Proof, files...)
}

func bootUbuntuInstaller(ctx context.Context, d Definition, credential ubuntuCredentialData, state, runtime, disk, media, acceleration string, files ...*os.File) error {
	iso, err := d.ISOFile(media)
	if err != nil {
		return err
	}
	if err := verifyUbuntuISO(ctx, iso, d.ISOSHA256); err != nil {
		return err
	}
	preparation, err := os.MkdirTemp(runtime, ".ubuntu-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(preparation)
	kernel, initrd := filepath.Join(preparation, "vmlinuz"), filepath.Join(preparation, "initrd")
	if err := exec.CommandContext(ctx, xorriso, "-osirrox", "on", "-indev", iso,
		"-extract", "/casper/vmlinuz", kernel, "-extract", "/casper/initrd", initrd).Run(); err != nil {
		return fmt.Errorf("extract the Ubuntu installer from the verified ISO: %w", err)
	}
	seed, err := ubuntuSeed(ctx, preparation, d, credential)
	if err != nil {
		return err
	}
	if !d.ZFSVolume.Valid() && d.SystemDiskStorageID == "" {
		if err := provisionDisk(ctx, disk, d.DiskGiB); err != nil {
			return err
		}
	}
	args, err := qemuArguments(d, disk, filepath.Join(runtime, "qmp.sock"), iso, acceleration)
	if err != nil {
		return err
	}
	seedBlock, err := fileBlock("ubuntu-seed", "raw", seed, true, false)
	if err != nil {
		return err
	}
	args = append(args, "-blockdev", seedBlock, "-device", "ide-cd,bus=ide.2,drive=ubuntu-seed",
		"-no-reboot", "-kernel", kernel, "-initrd", initrd,
		"-append", "autoinstall ds=nocloud console=ttyS0,115200n8")
	if err := writeUbuntuReceipt(state, ubuntuAttempt, credential.Proof); err != nil {
		return err
	}
	return runUbuntuProof(ctx, args, state, runtime, ubuntuInstall, credential.Proof, files...)
}

func verifyUbuntuISO(ctx context.Context, path, digest string) error {
	if !ValidMediaDigest(digest) || path == "" {
		return errors.New("Ubuntu Autoinstall requires a verified ISO")
	}
	media, err := os.Open(path)
	if err != nil {
		return err
	}
	defer media.Close()
	hash := sha256.New()
	buffer := make([]byte, 1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := media.Read(buffer)
		_, _ = hash.Write(buffer[:n])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("Ubuntu installation ISO failed SHA256 verification")
	}
	return nil
}

func runUbuntuProof(ctx context.Context, args []string, state, runtime, receipt, proof string, files ...*os.File) error {
	socket := filepath.Join(runtime, "ubuntu-proof.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()
		done <- collectUbuntuReceipt(conn, state, receipt, proof)
	}()
	args = append(args, "-chardev", "socket,id=ubuntu-proof,server=off,path="+socket,
		"-device", "virtio-serial-pci,id=ubuntu-ports",
		"-device", "virtserialport,bus=ubuntu-ports.0,nr=1,chardev=ubuntu-proof,name="+ubuntuPort)
	err = runQEMU(ctx, args, files...)
	_ = listener.Close()
	proofErr := <-done
	if err != nil {
		return err
	}
	return proofErr
}

func collectUbuntuReceipt(input io.Reader, state, receipt, proof string) error {
	records := bufio.NewScanner(io.LimitReader(input, 4096))
	records.Buffer(make([]byte, 256), 256)
	for records.Scan() {
		switch records.Text() {
		case receipt + " " + proof:
			return writeUbuntuReceipt(state, receipt, proof)
		case ubuntuFailure + " " + proof:
			if receipt == ubuntuInstall {
				return writeUbuntuReceipt(state, ubuntuFailure, proof)
			}
		case ubuntuBootFailure + " " + proof:
			if receipt == ubuntuBoot {
				return writeUbuntuReceipt(state, ubuntuBootFailure, proof)
			}
		}
	}
	if err := records.Err(); err != nil {
		return err
	}
	return errors.New("guest did not send the expected Ubuntu installation receipt")
}

func ubuntuSeed(ctx context.Context, preparation string, d Definition, credential ubuntuCredentialData) (string, error) {
	input := filepath.Join(preparation, "seed")
	if err := os.Mkdir(input, 0700); err != nil {
		return "", err
	}
	metadata, err := json.Marshal(map[string]string{"instance-id": d.ID, "local-hostname": credential.Profile.Hostname})
	if err != nil {
		return "", err
	}
	userData, err := ubuntuCloudConfig(credential, d)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(input, "meta-data"), metadata, 0600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(input, "user-data"), userData, 0600); err != nil {
		return "", err
	}
	image := filepath.Join(preparation, "cidata.iso")
	if err := exec.CommandContext(ctx, xorriso, "-as", "mkisofs", "-quiet", "-V", "CIDATA",
		"-J", "-R", "-o", image, input).Run(); err != nil {
		return "", fmt.Errorf("create the Ubuntu NoCloud volume: %w", err)
	}
	return image, nil
}

func ubuntuCloudConfig(credential ubuntuCredentialData, d Definition) ([]byte, error) {
	profile, err := credential.Profile.Normalize()
	if err != nil {
		return nil, err
	}
	credential.Profile = profile
	diskBus := d.DiskBus
	password := profile.PasswordHash
	if password == "" {
		password = "!"
	}
	systemDisk := "/dev/vda"
	if diskBus == DiskBusSATA {
		systemDisk = "/dev/sda"
	}
	install := map[string]any{
		"version": 1,
		"identity": map[string]string{
			"hostname": profile.Hostname, "username": profile.Username, "password": password,
		},
		"ssh": map[string]any{
			"install-server": len(profile.SSHKeys) > 0, "allow-pw": false, "authorized-keys": profile.SSHKeys,
		},
		"timezone": profile.Timezone,
		"storage": map[string]any{
			"layout": map[string]any{"name": "direct", "match": map[string]string{"path": systemDisk}},
		},
		"refresh-installer": map[string]bool{"update": false},
		"apt":               map[string]any{"geoip": false, "fallback": "offline-install"},
		"updates":           "security",
		"shutdown":          "poweroff",

		"error-commands": [][]string{{"/bin/sh", "-c", ubuntuWriteReceipt(ubuntuFailure, credential.Proof)}},
	}
	var verify string
	if profile.Network != nil {
		config, check, err := profile.Network.config(d)
		if err != nil {
			return nil, err
		}
		install["network"] = config
		verify = check
	}
	install["late-commands"] = [][]string{ubuntuLateCommand(credential, verify)}
	body, err := json.MarshalIndent(map[string]any{"autoinstall": install}, "", "  ")
	return append([]byte("#cloud-config\n"), body...), err
}

func ubuntuLateCommand(credential ubuntuCredentialData, verify string) []string {
	unit := "[Unit]\nDescription=Verify the installed BBHyper Ubuntu guest\n" +
		"Wants=cloud-config.service\nAfter=cloud-config.service\n" +
		"ConditionPathExists=!/var/lib/bbhyper-install-verified\n\n" +
		"[Service]\nType=oneshot\nExecStart=/bin/sh /usr/lib/bbhyper-install-verify\n" +
		"StandardOutput=journal+console\nStandardError=journal+console\n\n" +
		"[Install]\nWantedBy=multi-user.target\n"
	if verify != "" {
		unit = strings.Replace(unit, "After=cloud-config.service", "Wants=network-online.target\nAfter=cloud-config.service network-online.target systemd-resolved.service", 1)
	}
	check := strings.NewReplacer("@hostname@", credential.Profile.Hostname, "@username@", credential.Profile.Username,
		"@timezone@", credential.Profile.Timezone).Replace(ubuntuGuestCheck) + ubuntuSSHCheck(credential.Profile) + verify
	reportFailure := "set -eu\nfailed() {\n" +
		"printf 'BBHyper guest verification: %s\\n' \"$1\" >&2\n" +
		ubuntuWriteReceipt(ubuntuBootFailure, credential.Proof) + "\nexit 1\n}\n"
	script := reportFailure + check + "\n" + ubuntuWriteReceipt(ubuntuBoot, credential.Proof) + "\ntouch /var/lib/bbhyper-install-verified\n"
	stage := "test -s /target/etc/os-release\n" +
		"printf '%s' \"$1\" > /target/etc/systemd/system/bbhyper-install-verify.service\n" +
		"printf '%s' \"$2\" > /target/usr/lib/bbhyper-install-verify\n" +
		"chmod 0700 /target/usr/lib/bbhyper-install-verify\n" +
		"systemctl --root=/target enable bbhyper-install-verify.service\n" +
		ubuntuWriteReceipt(ubuntuInstall, credential.Proof)
	return []string{"/bin/sh", "-eu", "-c", stage, "bbhyper", unit, script}
}

const ubuntuGuestCheck = `grep -qx 'ID=ubuntu' /etc/os-release || failed "unexpected OS"
test "$(hostname -s)" = '@hostname@' || failed "hostname differs from profile"
getent passwd '@username@' > /dev/null || failed "configured account was not found"
test -e /etc/localtime && test -e '/usr/share/zoneinfo/@timezone@' || failed "time zone data is missing"
test "$(readlink -f /etc/localtime)" = "$(readlink -f '/usr/share/zoneinfo/@timezone@')" || failed "time zone differs from profile"
`

func ubuntuWriteReceipt(state, proof string) string {
	return `modprobe virtio_console
attempt=0
while ! test -c /dev/virtio-ports/org.bbhyper.install; do
    test "$attempt" -lt 20 || { printf '%s\n' 'BBHyper guest verification port unavailable' >&2; exit 1; }
    attempt=$((attempt + 1))
    sleep 1
done
printf '%s\n' '` + state + " " + proof + `' > /dev/virtio-ports/org.bbhyper.install
`
}
