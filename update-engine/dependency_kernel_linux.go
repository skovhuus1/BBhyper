package update

import (
	"context"
	"errors"
	"os"
	"strings"
)

func installedDependencyKernel(ctx context.Context, system *os.Root) (*DependencyKernel, error) {
	depends, err := dependencyCommand(ctx, "/dev/null", "/usr/bin/dpkg-query", "-W", "-f=${db:Status-Abbrev}\n${Depends}", DebianKernelPackage).Output()
	if err != nil {
		return nil, errors.New("could not read the installed Debian kernel metapackage")
	}
	status, fields, present := strings.Cut(string(depends), "\n")
	if !present || strings.TrimSpace(status) != "ii" {
		return nil, errors.New("the Debian kernel metapackage is not configured")
	}
	target, err := kernelDependency(fields)
	if err != nil {
		return nil, err
	}
	statusBytes, err := dependencyCommand(ctx, "/dev/null", "/usr/bin/dpkg-query", "-W", "-f=${db:Status-Abbrev}", "linux-image-"+target).Output()
	if err != nil || strings.TrimSpace(string(statusBytes)) != "ii" {
		return nil, errors.New("the selected Debian kernel package is not configured")
	}
	image, imageErr := system.Stat("boot/vmlinuz-" + target)
	initrd, initrdErr := system.Stat("boot/initrd.img-" + target)
	modules, modulesErr := system.Stat("lib/modules/" + target)
	if imageErr != nil || initrdErr != nil || modulesErr != nil || !image.Mode().IsRegular() || image.Size() == 0 ||
		!initrd.Mode().IsRegular() || initrd.Size() == 0 || !modules.IsDir() {
		return nil, errors.New("the selected Debian kernel image, initramfs or modules are incomplete")
	}
	release, err := system.ReadFile("proc/sys/kernel/osrelease")
	if err != nil {
		return nil, err
	}
	running := strings.TrimSpace(string(release))
	result := &DependencyKernel{Running: running, Installed: target, RebootRequired: running != target}
	if !result.Valid() {
		return nil, errors.New("could not validate the current and installed Debian kernel releases")
	}
	return result, nil
}

func kernelDependency(depends string) (string, error) {
	var target string
	for group := range strings.SplitSeq(depends, ",") {
		for alternative := range strings.SplitSeq(group, "|") {
			fields := strings.Fields(alternative)
			if len(fields) == 0 {
				continue
			}
			release, image := strings.CutPrefix(fields[0], "linux-image-")
			if !image || !kernelRelease.MatchString(release) || !strings.HasSuffix(release, "-amd64") {
				continue
			}
			if target != "" && target != release {
				return "", errors.New("the installed Debian kernel metapackage has multiple targets")
			}
			target = release
		}
	}
	if target == "" {
		return "", errors.New("the installed Debian kernel metapackage has no supported target")
	}
	return target, nil
}
