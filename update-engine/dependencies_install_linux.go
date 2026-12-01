package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const dependencyPolicy = "usr/sbin/policy-rc.d"

func InstallDebianDependencies(ctx context.Context, source *os.Root, expected string, keys []ed25519.PublicKey, simulate bool, log io.Writer) (DependencyInstallation, error) {
	if os.Geteuid() != 0 || !ValidID(expected) {
		return DependencyInstallation{}, errors.New("dependency installation requires root and an approved manifest identifier")
	}
	system, err := os.OpenRoot("/")
	if err != nil {
		return DependencyInstallation{}, err
	}
	defer system.Close()
	lock, err := lockNodeRoot(system, false)
	if err != nil {
		return DependencyInstallation{}, err
	}
	defer lock.Close()
	if err := requireNodePlatform(system, "amd64", "trixie"); err != nil {
		return DependencyInstallation{}, err
	}
	manifest, id, err := VerifyDependencies(source, keys, expected)
	if err != nil {
		return DependencyInstallation{}, err
	}
	directory, err := os.MkdirTemp("/var/tmp", "bbhyper-deps-")
	if err != nil {
		return DependencyInstallation{}, err
	}
	defer os.RemoveAll(directory)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return DependencyInstallation{}, err
	}
	defer root.Close()
	if err := SnapshotDependencies(ctx, source, root, manifest); err != nil {
		return DependencyInstallation{}, err
	}
	configuration, err := writeDependencyAPTConfig(root)
	if err != nil {
		return DependencyInstallation{}, err
	}
	if err := runDependencyCommand(ctx, configuration, log, "/usr/bin/apt-get", "update"); err != nil {
		return DependencyInstallation{}, err
	}
	result := DependencyInstallation{ManifestID: id, Packages: manifest.Packages, Simulated: simulate}
	args := append([]string{"--yes", "--no-install-recommends", "--no-remove", "install"}, manifest.Packages...)
	if simulate {
		if err := runDependencyCommand(ctx, configuration, log, "/usr/bin/apt-get", append([]string{"--simulate"}, args...)...); err != nil {
			return DependencyInstallation{}, err
		}
		return result, nil
	}
	if err := validateNodeParent(system, dependencyPolicy, false, false); err != nil {
		return DependencyInstallation{}, err
	}
	guard := "#!/bin/sh\n# BBHyper dependency manifest " + id + "\nexit 101\n"
	current, err := inspectInstalledFile(ctx, system, dependencyPolicy, nil, int64(len(guard)))
	expectedGuard := bootstrapConstantState(guard, 0755)
	if err != nil || (current != nil && !sameNodeFile(current, &expectedGuard)) {
		return DependencyInstallation{}, errors.New("an existing package service policy is incompatible with the approved install")
	}
	if current != nil {
		result.Resumed = true
		if err := runDependencyCommand(ctx, configuration, log, "/usr/bin/dpkg", "--configure", "-a"); err != nil {
			return DependencyInstallation{}, err
		}
	} else {
		if err := auditDependencyState(ctx, log); err != nil {
			return DependencyInstallation{}, err
		}
		if err := runDependencyCommand(ctx, configuration, log, "/usr/bin/apt-get", append([]string{"--simulate"}, args...)...); err != nil {
			return DependencyInstallation{}, err
		}
		if err := writeBootstrapConstant(system, dependencyPolicy, guard, 0755, id); err != nil {
			return DependencyInstallation{}, err
		}
	}
	if err := runDependencyCommand(ctx, configuration, log, "/usr/bin/apt-get", args...); err != nil {
		return DependencyInstallation{}, err
	}
	if err := auditDependencyState(ctx, log); err != nil {
		return DependencyInstallation{}, err
	}
	current, err = inspectInstalledFile(ctx, system, dependencyPolicy, nil, expectedGuard.Size)
	if err != nil || !sameNodeFile(current, &expectedGuard) {
		return DependencyInstallation{}, errors.New("package service policy changed while installing")
	}
	if err := system.Remove(dependencyPolicy); err != nil {
		return DependencyInstallation{}, err
	}
	if err := syncNodeSubdirectory(system, "usr/sbin"); err != nil {
		return DependencyInstallation{}, err
	}
	if slices.Contains(manifest.Packages, DebianKernelPackage) {
		result.Kernel, err = installedDependencyKernel(ctx, system)
		if err != nil {
			return DependencyInstallation{}, err
		}
	}
	return result, nil
}

func writeDependencyAPTConfig(root *os.Root) (string, error) {
	for _, dir := range []string{"lists", "archives", "empty"} {
		if err := root.Mkdir(dir, 0700); err != nil {
			return "", err
		}
	}
	if err := root.WriteFile("local.list", []byte("deb [trusted=yes] file:"+root.Name()+" ./\n"), 0600); err != nil {
		return "", err
	}
	settings := fmt.Sprintf(`Dir::Etc::parts "%[1]s/empty";
Dir::Etc::main "/dev/null";
Dir::Etc::sourcelist "%[1]s/local.list";
Dir::Etc::sourceparts "%[1]s/empty";
Dir::Etc::preferences "/dev/null";
Dir::Etc::preferencesparts "%[1]s/empty";
Dir::State::lists "%[1]s/lists";
Dir::Cache::archives "%[1]s/archives";
Dir::Cache::pkgcache "";
Dir::Cache::srcpkgcache "";
APT::Sandbox::User "root";
APT::Update::Error-Mode "any";
Acquire::Languages "none";
DPkg::Options { "--force-confold"; };
`, root.Name())
	if err := root.WriteFile("isolated.conf", []byte(settings), 0600); err != nil {
		return "", err
	}
	return filepath.Join(root.Name(), "isolated.conf"), nil
}

func dependencyCommand(ctx context.Context, config, program string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, program, args...)
	command.Env = []string{"APT_CONFIG=" + config, "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	command.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWNET, Setpgid: true}
	command.Cancel = func() error { return unix.Kill(-command.Process.Pid, unix.SIGTERM) }
	command.WaitDelay = 30 * time.Second
	return command
}

func runDependencyCommand(ctx context.Context, config string, log io.Writer, program string, args ...string) error {
	command := dependencyCommand(ctx, config, program, args...)
	command.Stdout, command.Stderr = log, log
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s in the offline dependency transaction: %w", filepath.Base(program), err)
	}
	return nil
}

func auditDependencyState(ctx context.Context, log io.Writer) error {
	command := dependencyCommand(ctx, "/dev/null", "/usr/bin/dpkg", "--audit")
	data, err := command.CombinedOutput()
	if err != nil || strings.TrimSpace(string(data)) != "" {
		if log != nil {
			_, _ = log.Write(data)
		}
		return errors.New("dpkg reports unfinished package changes")
	}
	return nil
}
