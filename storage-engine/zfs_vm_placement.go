package storage

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	zfsMirrorVdev = regexp.MustCompile(`^mirror-[0-9]+$`)
	zfsParityVdev = regexp.MustCompile(`^(?:raidz([123])-[0-9]+|draid([123]):[0-9]+d:[0-9]+c:[0-9]+s-[0-9]+)$`)
)

func observeZFSVMPlacement(ctx context.Context, names []string) map[string]*ZFSVMPlacement {
	placement, _ := observeZFSVMTopology(ctx, names)
	return placement
}

func observeZFSVMTopology(ctx context.Context, names []string) (map[string]*ZFSVMPlacement, map[string][]string) {
	zpool, err := exec.LookPath("zpool")
	if err != nil {
		return nil, nil
	}
	output, err := runZFSQuery(ctx, 3*time.Second, zpool, append([]string{"status", "-LPp"}, names...)...)
	if err != nil {
		return nil, nil
	}
	return parseZFSVMTopology(string(output), zfsVMDevice, blockBackingForPath)
}

func parseZFSVMPlacement(output string, device func(string) (string, bool)) map[string]*ZFSVMPlacement {
	placement, _ := parseZFSVMTopology(output, device, nil)
	return placement
}

func parseZFSVMTopology(output string, device func(string) (string, bool), backing func(string) *BlockBacking) (map[string]*ZFSVMPlacement, map[string][]string) {
	placement := make(map[string]*ZFSVMPlacement)
	devices := make(map[string][]string)
	for block := range strings.SplitSeq("\n"+output, "\n  pool: ") {
		name, _, ok := strings.Cut(block, "\n")
		if !ok || !zfsPoolName.MatchString(name) {
			continue
		}
		if observed, leaves := parseZFSPoolPlacement(name, block, device); observed != nil {
			placement[name] = observed
			var disks []string
			for _, leaf := range leaves {
				if backing == nil {
					break
				}
				source := backing(leaf)
				if source == nil || len(source.Disks) == 0 {
					disks = nil
					break
				}
				disks = append(disks, source.Disks...)
			}
			if len(disks) != 0 {
				devices[name] = sortBackingDisks(disks)
			}
		}
	}
	return placement, devices
}

type zfsPlacementVdev struct {
	name   string
	leaves []string
}

func parseZFSPoolPlacement(name, block string, device func(string) (string, bool)) (_ *ZFSVMPlacement, leaves []string) {
	_, config, ok := strings.Cut(block, "\nconfig:\n\n")
	if !ok {
		return nil, nil
	}
	rows := strings.SplitN(config, "\n", 3)
	if len(rows) < 3 || !strings.HasPrefix(rows[0], "\tNAME ") {
		return nil, nil
	}
	state := strings.Index(rows[0], "STATE")
	poolName, online := zfsPlacementRow(rows[1], state, 0)
	if !online || poolName != name {
		return nil, nil
	}
	var groups []zfsPlacementVdev
	ignored := false
	hasData := false
	class := "data"
	for line := range strings.SplitSeq(rows[2], "\n") {
		if line == "" {
			break
		}
		if !strings.HasPrefix(line, "\t") {
			return nil, nil
		}
		row := line[1:]
		if !strings.HasPrefix(row, " ") {
			class = strings.TrimSpace(row)
			switch class {
			case "dedup", "special":
				ignored = false
			case "logs", "cache", "spares":
				ignored = true
			default:
				return nil, nil
			}
			continue
		}
		if ignored {
			continue
		}
		switch indent := len(row) - len(strings.TrimLeft(row, " ")); indent {
		case 2:
			vdev, online := zfsPlacementRow(line, state, indent)
			if !online {
				return nil, nil
			}
			hasData = hasData || class == "data"
			groups = append(groups, zfsPlacementVdev{name: vdev})
		case 4:
			if len(groups) == 0 {
				return nil, nil
			}
			leaf, online := zfsPlacementRow(line, state, indent)
			if !online || !strings.HasPrefix(leaf, "/") {
				return nil, nil
			}
			parent := &groups[len(groups)-1]
			parent.leaves = append(parent.leaves, leaf)
		default:
			// A temporary replacing or spare subtree does not prove a stable layout.
			return nil, nil
		}
	}
	if !hasData {
		return nil, nil
	}

	result := &ZFSVMPlacement{VdevFailures: MaxVdevFailures, SolidState: true}
	disks := make(map[string]bool)
	for _, vdev := range groups {
		var failures uint8
		switch {
		case zfsMirrorVdev.MatchString(vdev.name) && len(vdev.leaves) >= 2:
			failures = uint8(min(len(vdev.leaves)-1, MaxVdevFailures))
		case len(vdev.leaves) == 0 && strings.HasPrefix(vdev.name, "/"):
			vdev.leaves = []string{vdev.name}
		default:
			parity := zfsParityVdev.FindStringSubmatch(vdev.name)
			if parity == nil {
				return nil, nil
			}
			tier := parity[1] + parity[2]
			failures = tier[0] - '0'
			if len(vdev.leaves) <= int(failures) {
				return nil, nil
			}
		}
		result.VdevFailures = min(result.VdevFailures, failures)
		for _, path := range vdev.leaves {
			leaves = append(leaves, path)
			disk, solid := device(path)
			result.SolidState = result.SolidState && solid
			if disk == "" {
				disk = path
			}
			if disks[disk] {
				result.VdevFailures = 0
			}
			disks[disk] = true
		}
	}
	return result, leaves
}

func zfsPlacementRow(line string, state, indent int) (string, bool) {
	if state < indent+4 || len(line) <= state || !strings.HasPrefix(line, "\t") {
		return "", false
	}
	name := strings.TrimSpace(line[1+indent : state])
	status := strings.Fields(line[state:])
	return name, name != "" && len(status) >= 4 && status[0] == "ONLINE" &&
		status[1] == "0" && status[2] == "0" && status[3] == "0"
}

func zfsVMDevice(path string) (string, bool) {
	if !strings.HasPrefix(path, "/dev/") {
		return "", false
	}
	block, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Dir(block) != "/dev" {
		return "", false
	}
	info, err := os.Stat(block)
	if err != nil || info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return "", false
	}
	sys, err := filepath.EvalSymlinks(filepath.Join("/sys/class/block", filepath.Base(block)))
	if err != nil {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(sys, "partition")); err == nil {
		sys = filepath.Dir(sys)
	}
	if strings.HasPrefix(sys, "/sys/devices/virtual/") {
		return sys, false
	}
	rotational, err := os.ReadFile(filepath.Join(sys, "queue", "rotational"))
	return sys, err == nil && strings.TrimSpace(string(rotational)) == "0"
}
