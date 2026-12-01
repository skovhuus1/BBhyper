package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const grubConfig = "boot/grub/grub.cfg"
const grubEnv = "/boot/grub/grubenv"
const rebootUnit = "bbh-bootstrap-reboot"

var grubPartitionID = regexp.MustCompile(`^[a-zA-Z0-9-]{1,128}$`)

func prepareBootstrapReboot(ctx context.Context, system *os.Root, reboot BootstrapReboot) (string, error) {
	if reboot.Kernel == "" && !reboot.Approved {
		return "", nil
	}
	if !ValidBootstrapKernel(reboot.Kernel) {
		return "", errors.New("restart requires an approved Debian kernel release")
	}
	kernel, err := installedDependencyKernel(ctx, system)
	if err != nil {
		return "", err
	}
	if kernel.Installed != reboot.Kernel {
		return "", errors.New("the installed kernel no longer matches the approved dependency receipt")
	}
	if !kernel.RebootRequired {
		return "", nil
	}
	if !reboot.Approved {
		return "", ErrBootstrapRebootApproval
	}
	return planGRUBBoot(ctx, system, kernel.Installed)
}

// ScheduleBootstrapReboot only runs after management has durably saved the
// agent identity and confirmed the restart on this SSH session.
func ScheduleBootstrapReboot(ctx context.Context, kernel string) (resultErr error) {
	if os.Geteuid() != 0 || !ValidBootstrapKernel(kernel) {
		return ErrBootstrapBootloader
	}
	system, err := os.OpenRoot("/")
	if err != nil {
		return err
	}
	defer system.Close()
	lock, err := lockNodeRoot(system, false)
	if err != nil {
		return err
	}
	defer lock.Close()
	entry, err := prepareBootstrapReboot(ctx, system, BootstrapReboot{Kernel: kernel, Approved: true})
	if err != nil || entry == "" {
		return err
	}
	next, err := readGRUBNext(ctx)
	if err != nil || (next != "" && next != entry) {
		return ErrBootstrapBootloader
	}
	if rebootTimerActive(ctx) {
		if next == entry {
			return nil
		}
		return ErrBootstrapBootloader
	}
	if next == "" {
		defer func() {
			if resultErr == nil {
				return
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if rebootTimerActive(cleanup) {
				return
			}
			if latest, err := readGRUBNext(cleanup); err == nil && latest == entry {
				resultErr = errors.Join(resultErr, runActivationCommand(cleanup, "/usr/bin/grub-editenv", grubEnv, "unset", "next_entry"))
			}
		}()
		if err := runActivationCommand(ctx, "/usr/sbin/grub-reboot", entry); err != nil {
			return fmt.Errorf("%w: %v", ErrBootstrapBootloader, err)
		}
	}
	written, err := readGRUBNext(ctx)
	if err != nil || written != entry {
		return ErrBootstrapBootloader
	}
	return runActivationCommand(ctx, "/usr/bin/systemd-run", "--quiet", "--unit="+rebootUnit, "--on-active=8s",
		"--timer-property=AccuracySec=1s", "--setenv=SYSTEMCTL_SKIP_AUTO_SOFT_REBOOT=1",
		"/usr/bin/systemctl", "--no-block", "reboot")
}

func rebootTimerActive(ctx context.Context) bool {
	return exec.CommandContext(ctx, "/usr/bin/systemctl", "is-active", "--quiet", rebootUnit+".timer").Run() == nil
}

func planGRUBBoot(ctx context.Context, system *os.Root, kernel string) (string, error) {
	if err := validateNodeParent(system, grubConfig, false, false); err != nil {
		return "", ErrBootstrapBootloader
	}
	config, err := readMetadata(system, grubConfig, 4<<20)
	if err != nil {
		return "", ErrBootstrapBootloader
	}
	info, err := system.Lstat(strings.TrimPrefix(grubEnv, "/"))
	if err != nil {
		return "", ErrBootstrapBootloader
	}
	uid, _ := nodeOwner(info)
	if !info.Mode().IsRegular() || uid != 0 || info.Mode().Perm()&0022 != 0 || info.Size() != 1024 {
		return "", ErrBootstrapBootloader
	}
	abstraction, err := exec.CommandContext(ctx, "/usr/sbin/grub-probe", "--target=abstraction", "/boot/grub").Output()
	if err != nil || strings.TrimSpace(string(abstraction)) != "" {
		return "", ErrBootstrapBootloader
	}
	filesystem, err := exec.CommandContext(ctx, "/usr/sbin/grub-probe", "--target=fs", "/boot/grub").Output()
	if fs := strings.TrimSpace(string(filesystem)); err != nil || (fs != "ext2" && fs != "fat") {
		return "", ErrBootstrapBootloader
	}
	entry, err := grubKernelEntry(string(config), kernel)
	if err != nil {
		return "", err
	}
	next, err := readGRUBNext(ctx)
	if err != nil || (next != "" && next != entry) {
		return "", ErrBootstrapBootloader
	}
	return entry, nil
}

func grubKernelEntry(config, kernel string) (string, error) {
	if !ValidBootstrapKernel(kernel) || !strings.Contains(config, `set default="${next_entry}"`) ||
		!strings.Contains(config, "save_env next_entry") {
		return "", ErrBootstrapBootloader
	}
	var partition, result string
	for line := range strings.SplitSeq(config, "\n") {
		if line == "}" || strings.HasPrefix(line, "submenu ") {
			partition = ""
		}
		text := strings.TrimSpace(line)
		_, value, present := strings.Cut(text, " $menuentry_id_option '")
		if !present {
			continue
		}
		id, _, present := strings.Cut(value, "' {")
		if !present {
			continue
		}
		if strings.HasPrefix(text, "submenu ") {
			if suffix, ok := strings.CutPrefix(id, "gnulinux-advanced-"); ok && grubPartitionID.MatchString(suffix) {
				partition = suffix
			}
			continue
		}
		if partition != "" && strings.HasPrefix(text, "menuentry ") && id == "gnulinux-"+kernel+"-advanced-"+partition {
			if result != "" {
				return "", ErrBootstrapBootloader
			}
			result = "gnulinux-advanced-" + partition + ">" + id
		}
	}
	if result == "" {
		return "", ErrBootstrapBootloader
	}
	return result, nil
}

func readGRUBNext(ctx context.Context) (string, error) {
	output, err := exec.CommandContext(ctx, "/usr/bin/grub-editenv", grubEnv, "list").Output()
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(output), "\n") {
		if value, ok := strings.CutPrefix(line, "next_entry="); ok {
			return value, nil
		}
	}
	return "", nil
}
