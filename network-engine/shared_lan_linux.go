package network

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	ifupdownConfig = "/etc/network/interfaces"
	ifupdownParts  = "/etc/network/interfaces.d"
)

var ifupdownSourceName = regexp.MustCompile("^[A-Za-z0-9_-]+$")

// PreviewSharedLAN reads the live management route, its persistent profile and
// the selected port group without changing the host's network.
func PreviewSharedLAN(ctx context.Context, vlan uint16) (SharedLANPlan, error) {
	plan, _, err := planSharedLAN(ctx, vlan)
	return plan, err
}

func planSharedLAN(ctx context.Context, vlan uint16) (SharedLANPlan, sharedLANProfile, error) {
	if vlan < 2 || vlan > MaxVLAN {
		return SharedLANPlan{}, sharedLANProfile{}, sharedLANConfigError("select a guest port group")
	}
	if err := hostUsesIfupdown(ctx); err != nil {
		return SharedLANPlan{}, sharedLANProfile{}, sharedLANConfigError("management needs ifupdown without NetworkManager or systemd-networkd")
	}
	if _, err := run(ctx, "/usr/bin/systemctl", "is-active", "--quiet", "networking.service"); err != nil {
		return SharedLANPlan{}, sharedLANProfile{}, sharedLANConfigError("ifupdown networking is not active")
	}
	plan, err := sharedLANManagement(ctx)
	if err != nil {
		return SharedLANPlan{}, sharedLANProfile{}, err
	}
	configuration, profile, err := readSharedLANConfiguration(plan.Device.Interface)
	if err != nil {
		return SharedLANPlan{}, sharedLANProfile{}, err
	}
	if !sharedLANProfileMatches(plan, profile) {
		return SharedLANPlan{}, sharedLANProfile{}, sharedLANConfigError("the configured management address or gateway differs from the live network")
	}
	plan.Method = profile.method
	err = WithGroupLock(ctx, GroupsDir, func() error {
		return withLock(ctx, ovsLockPath(), func() error {
			if err := CheckExistingSwitch(ctx); err != nil {
				return err
			}
			current, err := readUplink(ctx, plan.Device)
			if err != nil {
				return err
			}
			if current != nil {
				return ErrUplinkProtected
			}
			group, err := Group(GroupsDir, vlan)
			if err != nil {
				return err
			}
			plan.PortGroup = UplinkVLAN{VLAN: group.VLAN, Generation: group.Generation}
			return validateUplinkGroups(ctx, plan.Device.Interface, UplinkBinding{
				Groups: []UplinkVLAN{plan.PortGroup}, Untagged: true, LANDefault: true,
			})
		})
	})
	if err != nil {
		return SharedLANPlan{}, sharedLANProfile{}, err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return SharedLANPlan{}, sharedLANProfile{}, err
	}
	revision := sha256.New()
	if err := json.NewEncoder(revision).Encode(plan); err != nil {
		return SharedLANPlan{}, sharedLANProfile{}, err
	}
	revision.Write(boot)
	revision.Write(configuration)
	revision.Write(profile.candidate)
	plan.Revision = hex.EncodeToString(revision.Sum(nil))
	return plan, profile, nil
}

func sharedLANDefaultRoute(ctx context.Context) (netip.Addr, string, error) {
	raw, err := run(ctx, "/usr/sbin/ip", "-j", "-4", "route", "show", "table", "main", "default")
	if err != nil {
		return netip.Addr{}, "", err
	}
	var routes []struct {
		Device   string          `json:"dev"`
		Gateway  netip.Addr      `json:"gateway"`
		Nexthops json.RawMessage `json:"nexthops"`
	}
	if err := json.Unmarshal([]byte(raw), &routes); err != nil {
		return netip.Addr{}, "", err
	}
	if len(routes) != 1 || !routes[0].Gateway.Is4() || len(routes[0].Nexthops) != 0 ||
		!uplinkName.MatchString(routes[0].Device) {
		return netip.Addr{}, "", sharedLANConfigError("management needs a single IPv4 default route")
	}
	return routes[0].Gateway, routes[0].Device, nil
}

func sharedLANManagement(ctx context.Context) (SharedLANPlan, error) {
	gateway, name, err := sharedLANDefaultRoute(ctx)
	if err != nil {
		return SharedLANPlan{}, err
	}
	if !physicalEthernet(name) {
		return SharedLANPlan{}, sharedLANConfigError("a single IPv4 default route on a physical Ethernet port is required")
	}
	if _, err := run(ctx, "/usr/sbin/ifquery", "--state", name); err != nil {
		return SharedLANPlan{}, sharedLANConfigError("the management port was not brought up by ifupdown")
	}
	links, err := os.ReadDir(filepath.Join("/sys/class/net", name))
	if err != nil {
		return SharedLANPlan{}, err
	}
	for _, link := range links {
		if link.Name() == "master" || strings.HasPrefix(link.Name(), "upper_") {
			return SharedLANPlan{}, sharedLANConfigError("the management port already belongs to another device")
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return SharedLANPlan{}, err
	}
	var plan SharedLANPlan
	for _, iface := range ifaces {
		switch iface.Name {
		case sharedManagementInterface:
			return SharedLANPlan{}, sharedLANConfigError("the internal management interface already exists")
		case name:
			plan.Device = uplinkDevice(iface)
			plan.LinkUp = iface.Flags&net.FlagRunning != 0
			if iface.Flags&net.FlagUp == 0 || !plan.Device.Valid() {
				return SharedLANPlan{}, sharedLANConfigError("the management port has no active Ethernet identity")
			}
			addresses, err := iface.Addrs()
			if err != nil {
				return SharedLANPlan{}, err
			}
			for _, address := range addresses {
				prefix, err := netip.ParsePrefix(address.String())
				if err != nil {
					return SharedLANPlan{}, err
				}
				if prefix.Addr().IsGlobalUnicast() {
					plan.Addresses = append(plan.Addresses, prefix)
				}
			}
		}
	}
	slices.SortFunc(plan.Addresses, func(a, b netip.Prefix) int {
		return strings.Compare(a.String(), b.String())
	})
	var ipv4 []netip.Prefix
	for _, address := range plan.Addresses {
		if address.Addr().Is4() {
			ipv4 = append(ipv4, address)
		}
	}
	if len(ipv4) != 1 || !ipv4[0].Contains(gateway) {
		return SharedLANPlan{}, sharedLANConfigError("management needs a single IPv4 address on the default gateway's subnet")
	}
	if err := verifySharedManagementAddresses(plan.Addresses); err != nil {
		return SharedLANPlan{}, err
	}
	plan.ManagementDevice = sharedManagementInterface
	plan.Gateway = gateway
	return plan, nil
}

func verifySharedManagementAddresses(addresses []netip.Prefix) error {
	configured, err := readIfupdownConfig("/etc/bbhyper/management-address")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	managed, err := readIfupdownConfig("/etc/bbhyper-agent/managed/binding.json")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var binding struct {
		Address string
	}
	if len(managed) != 0 {
		if err := json.Unmarshal(managed, &binding); err != nil || binding.Address == "" {
			return sharedLANConfigError("the registered management address could not be read")
		}
	}
	for _, expected := range []string{strings.TrimSpace(string(configured)), binding.Address} {
		if expected != "" && !slices.ContainsFunc(addresses, func(address netip.Prefix) bool {
			return address.Addr().String() == expected
		}) {
			return sharedLANConfigError("the default route does not use this host's management address")
		}
	}
	return nil
}

func readSharedLANConfiguration(device string) ([]byte, sharedLANProfile, error) {
	data, err := readIfupdownConfig(ifupdownConfig)
	if err != nil {
		return nil, sharedLANProfile{}, err
	}
	parts, err := ifupdownConfigParts(data)
	if err != nil {
		return nil, sharedLANProfile{}, err
	}
	digest := sha256.New()
	paths := append([]string{ifupdownConfig}, parts...)
	var selected sharedLANProfile
	for _, path := range paths {
		if path != ifupdownConfig {
			data, err = readIfupdownConfig(path)
			if err != nil {
				return nil, sharedLANProfile{}, err
			}
			for line := range strings.SplitSeq(string(data), "\n") {
				fields := strings.Fields(line)
				if len(fields) != 0 && (fields[0] == "source" || fields[0] == "source-directory") {
					return nil, sharedLANProfile{}, sharedLANConfigError("nested ifupdown sources require local configuration")
				}
			}
		}
		digest.Write([]byte(path))
		digest.Write([]byte{0})
		digest.Write(data)
		digest.Write([]byte{0})
		profile, err := sharedLANProfileFor(data, device)
		if err != nil {
			return nil, sharedLANProfile{}, err
		}
		if !profile.changed {
			continue
		}
		if selected.changed {
			return nil, sharedLANProfile{}, sharedLANConfigError("management declarations are split across multiple ifupdown files")
		}
		profile.path, profile.original = path, data
		selected = profile
	}
	if selected.method == "" {
		return nil, sharedLANProfile{}, sharedLANConfigError("no DHCP or static IPv4 declaration was found for management")
	}
	return digest.Sum(nil), selected, nil
}

func ifupdownConfigParts(data []byte) ([]string, error) {
	var wildcard, directory bool
	for line := range strings.SplitSeq(string(data), "\n") {
		content, _, _ := strings.Cut(line, "#")
		fields := strings.Fields(content)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "source":
			if len(fields) != 2 || fields[1] != ifupdownParts+"/*" || wildcard || directory {
				return nil, sharedLANConfigError("an unsupported ifupdown source is configured")
			}
			wildcard = true
		case "source-directory":
			if len(fields) != 2 || fields[1] != ifupdownParts || directory || wildcard {
				return nil, sharedLANConfigError("an unsupported ifupdown source directory is configured")
			}
			directory = true
		}
	}
	if !wildcard && !directory {
		return nil, nil
	}
	var metadata unix.Stat_t
	if err := unix.Lstat(ifupdownParts, &metadata); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if metadata.Mode&unix.S_IFMT != unix.S_IFDIR || metadata.Uid != 0 || metadata.Mode&0o022 != 0 {
		return nil, sharedLANConfigError("the ifupdown source directory must be protected by root")
	}
	entries, err := os.ReadDir(ifupdownParts)
	if err != nil {
		return nil, err
	}
	var parts []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || directory && !ifupdownSourceName.MatchString(name) {
			continue
		}
		if entry.IsDir() {
			return nil, sharedLANConfigError("nested ifupdown source directories are not supported")
		}
		parts = append(parts, filepath.Join(ifupdownParts, name))
	}
	return parts, nil
}

func readIfupdownConfig(path string) ([]byte, error) {
	return readProtectedSharedLANFile(path, 128<<10)
}

func readProtectedSharedLANFile(path string, maxConfigSize int64) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Uid != 0 || info.Mode&0o022 != 0 || info.Nlink != 1 {
		return nil, sharedLANConfigError("ifupdown configuration files must be regular files protected by root")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxConfigSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxConfigSize || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return nil, sharedLANConfigError("the ifupdown configuration is too large or is not text")
	}
	return data, nil
}
