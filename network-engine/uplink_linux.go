package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	uplinkOwner      = "external_ids:bbhyper-guest-uplink"
	uplinkMAC        = "external_ids:bbhyper-uplink-mac"
	uplinkGroups     = "external_ids:bbhyper-uplink-groups"
	uplinkDefaultKey = "bbhyper-lan-default"
	uplinkDefault    = "external_ids:" + uplinkDefaultKey
)

func GuestUplinks(ctx context.Context) ([]UplinkObservation, error) {
	devices, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	if err := CheckExistingSwitch(ctx); err != nil {
		return nil, err
	}
	uplinks := make([]UplinkObservation, 0)
	for _, iface := range devices {
		device := uplinkDevice(iface)
		if !device.Valid() || !physicalEthernet(iface.Name) {
			continue
		}
		entry := UplinkObservation{Device: device}
		observeUplinkLink(filepath.Join("/sys/class/net", iface.Name), &entry)
		entry.Binding, err = readUplink(ctx, device)
		if err == nil {
			err = verifyDedicatedInterface(ctx, iface, entry.Binding != nil)
		}
		switch {
		case errors.Is(err, ErrUplinkProtected):
			entry.Blocked = "uplink_protected"
		case errors.Is(err, ErrUplinkUnsupported):
			entry.Blocked = "uplink_unsupported"
		case err != nil:
			return nil, err
		}
		if entry.Blocked == "uplink_protected" && entry.Binding != nil && entry.Binding.LANDefault &&
			!availableLANDefault(ctx, iface.Name, *entry.Binding) {
			entry.Binding.LANDefault = false
		}
		uplinks = append(uplinks, entry)
	}
	return uplinks, nil
}

// DefaultLANUplink reports the saved default separately from its current link state.
func DefaultLANUplink(ctx context.Context) (UplinkVLAN, bool, bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	raw, err := ovs(ctx, "--data=bare", "--no-heading", "--columns=name", "find", "Port", uplinkDefault+"=true")
	if err != nil || !uplinkName.MatchString(raw) {
		return UplinkVLAN{}, false, false
	}
	iface, err := net.InterfaceByName(raw)
	if err != nil || !physicalEthernet(raw) {
		return UplinkVLAN{}, false, false
	}
	binding, err := readUplink(ctx, uplinkDevice(*iface))
	if err != nil || binding == nil || !binding.LANDefault || !availableLANDefault(ctx, raw, *binding) {
		return UplinkVLAN{}, false, false
	}
	group := binding.Groups[0]
	if CheckVMGroup(GroupsDir, group.VLAN, group.Generation) != nil {
		return UplinkVLAN{}, false, false
	}
	return group, iface.Flags&net.FlagRunning != 0, binding.Untagged
}

func observeUplinkLink(directory string, entry *UplinkObservation) {
	carrier, _ := os.ReadFile(filepath.Join(directory, "carrier"))
	entry.LinkUp = strings.TrimSpace(string(carrier)) == "1"
	if entry.LinkUp {
		speed, _ := readUplinkCounter(directory, "speed", 32)
		entry.SpeedMbps = uint32(speed)
		raw, _ := os.ReadFile(filepath.Join(directory, "duplex"))
		if duplex := strings.TrimSpace(string(raw)); duplex == "full" || duplex == "half" {
			entry.Duplex = duplex
		}
	}
	statistics := filepath.Join(directory, "statistics")
	received, hasReceived := readUplinkCounter(statistics, "rx_bytes", 64)
	sent, hasSent := readUplinkCounter(statistics, "tx_bytes", 64)
	if hasReceived && hasSent {
		entry.Traffic = &UplinkTrafficSample{SampledAtMillis: time.Now().UnixMilli(), ReceiveBytes: received, SendBytes: sent}
	}
}

func readUplinkCounter(directory, name string, width int) (uint64, bool) {
	raw, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, width)
	if err != nil {
		return 0, false
	}
	return value, true
}

func PreviewUplink(ctx context.Context, operation string, change UplinkChange) (UplinkPlan, error) {
	if !uplinkOperation.MatchString(operation) || !change.Valid() {
		return UplinkPlan{}, errors.New("invalid guest uplink request")
	}
	var plan UplinkPlan
	err := WithGroupLock(ctx, GroupsDir, func() error {
		return withLock(ctx, ovsLockPath(), func() error {
			iface, err := net.InterfaceByName(change.Interface)
			if err != nil || !physicalEthernet(change.Interface) {
				return ErrUplinkProtected
			}
			plan.Device = uplinkDevice(*iface)
			if !plan.Device.Valid() {
				return ErrUplinkProtected
			}
			plan.Before, err = readUplink(ctx, plan.Device)
			if err != nil {
				return err
			}
			if err := verifyDedicatedInterface(ctx, *iface, plan.Before != nil); err != nil {
				return err
			}
			if change.Remove {
				if plan.Before == nil {
					return ErrUplinkChanged
				}
				return nil
			}
			binding := UplinkBinding{Operation: operation, Groups: make([]UplinkVLAN, len(change.VLANs)),
				Untagged: change.Untagged, LANDefault: change.LANDefault}
			for i, vlan := range change.VLANs {
				group, err := Group(GroupsDir, vlan)
				if err != nil {
					return errors.Join(ErrUplinkChanged, err)
				}
				binding.Groups[i] = UplinkVLAN{VLAN: vlan, Generation: group.Generation}
			}
			plan.After = &binding
			if !plan.Valid() {
				return ErrUplinkChanged
			}
			return validateUplinkGroups(ctx, change.Interface, binding)
		})
	})
	return plan, err
}

func ApplyUplink(ctx context.Context, operation string, plan UplinkPlan) error {
	if !uplinkOperation.MatchString(operation) || !plan.Valid() || (plan.After != nil && plan.After.Operation != operation) {
		return errors.New("invalid guest uplink plan")
	}
	return WithGroupLock(ctx, GroupsDir, func() error {
		return withLock(ctx, ovsLockPath(), func() error {
			iface, err := net.InterfaceByName(plan.Device.Interface)
			if err != nil || uplinkDevice(*iface) != plan.Device || !physicalEthernet(plan.Device.Interface) {
				return ErrUplinkChanged
			}
			current, err := readUplink(ctx, plan.Device)
			if err != nil {
				return err
			}
			if err := verifyDedicatedInterface(ctx, *iface, current != nil); err != nil {
				return err
			}
			if plan.After != nil {
				if err := validateUplinkGroups(ctx, plan.Device.Interface, *plan.After); err != nil {
					return err
				}
			}
			if sameUplink(current, plan.After) {
				return confirmUplink(ctx, plan.Device, plan.After)
			}
			if !sameUplink(current, plan.Before) {
				return ErrUplinkChanged
			}
			err = changeUplink(ctx, plan.Device, plan.Before, plan.After)
			if err == nil {
				err = confirmUplink(ctx, plan.Device, plan.After)
			}
			if err != nil {
				return restoreUplink(ctx, plan, err)
			}
			return nil
		})
	})
}

// RestoreGuestUplinks reapplies link state for existing BBHyper uplinks. OVS
// persists the binding, but the kernel does not retain link flags on reboot.
func RestoreGuestUplinks(ctx context.Context) error {
	if _, err := exec.LookPath("ifquery"); err != nil {
		return nil
	}
	if exists, err := switchExists(ctx); err != nil || !exists {
		return err
	}
	return WithGroupLock(ctx, GroupsDir, func() error {
		return withLock(ctx, ovsLockPath(), func() error {
			if err := checkSwitch(ctx); err != nil {
				return err
			}
			ports, err := ovs(ctx, "list-ports", Switch)
			if err != nil {
				return err
			}
			var failures error
			for name := range strings.FieldsSeq(ports) {
				if err := ctx.Err(); err != nil {
					return errors.Join(failures, err)
				}
				if err := restoreGuestUplinkLink(ctx, name); err != nil {
					failures = errors.Join(failures, fmt.Errorf("restore guest uplink %s: %w", name, err))
				}
			}
			return failures
		})
	})
}

func restoreGuestUplinkLink(ctx context.Context, name string) error {
	if !physicalEthernet(name) {
		return nil
	}
	iface, err := net.InterfaceByName(name)
	if err != nil || iface.Flags&net.FlagUp != 0 {
		return err
	}
	device := uplinkDevice(*iface)
	if !device.Valid() {
		return ErrUplinkProtected
	}
	binding, err := readUplink(ctx, device)
	if errors.Is(err, ErrUplinkProtected) {
		return nil
	}
	if err != nil || binding == nil {
		return err
	}
	if err := verifyDedicatedInterface(ctx, *iface, true); err != nil {
		return err
	}
	if err := validateUplinkGroups(ctx, name, *binding); err != nil {
		return err
	}
	return confirmUplink(ctx, device, binding)
}

func uplinkDevice(iface net.Interface) UplinkDevice {
	return UplinkDevice{Interface: iface.Name, MAC: iface.HardwareAddr.String(), Index: iface.Index, MTU: iface.MTU}
}

func physicalEthernet(name string) bool {
	if !uplinkName.MatchString(name) {
		return false
	}
	base := filepath.Join("/sys/class/net", name)
	kind, err := os.ReadFile(filepath.Join(base, "type"))
	if err != nil || strings.TrimSpace(string(kind)) != "1" {
		return false
	}
	if _, err := os.Stat(filepath.Join(base, "device")); err != nil {
		return false
	}
	for _, wireless := range []string{"wireless", "phy80211"} {
		if _, err := os.Stat(filepath.Join(base, wireless)); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

func verifyDedicatedInterface(ctx context.Context, iface net.Interface, attached bool) error {
	if attached {
		owner, err := sharedLANPortOwner(ctx, iface.Name)
		if err != nil {
			return err
		}
		if owner != "" {
			return ErrUplinkProtected
		}
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return err
	}
	for _, address := range addresses {
		ip, _, err := net.ParseCIDR(address.String())
		if err != nil || ip.To4() != nil || !ip.IsLinkLocalUnicast() {
			return ErrUplinkProtected
		}
	}
	links, err := os.ReadDir(filepath.Join("/sys/class/net", iface.Name))
	if err != nil {
		return err
	}
	for _, link := range links {
		if link.Name() == "master" {
			master, err := os.Readlink(filepath.Join("/sys/class/net", iface.Name, "master"))
			if !attached || err != nil || filepath.Base(master) != "ovs-system" {
				return ErrUplinkProtected
			}
		}
		if strings.HasPrefix(link.Name(), "upper_") && (!attached || link.Name() != "upper_ovs-system") {
			return ErrUplinkProtected
		}
	}
	for _, family := range []string{"-4", "-6"} {
		raw, err := run(ctx, "/usr/sbin/ip", "-j", family, "route", "show", "table", "all", "dev", iface.Name)
		if err != nil {
			return errors.Join(ErrUplinkUnsupported, err)
		}
		var routes []struct {
			Destination string `json:"dst"`
		}
		if err := json.Unmarshal([]byte(raw), &routes); err != nil {
			return errors.Join(ErrUplinkUnsupported, err)
		}
		for _, route := range routes {
			if family == "-4" || !auxiliaryIPv6Route(route.Destination) {
				return ErrUplinkProtected
			}
		}
	}
	return protectHostNetworkConfiguration(ctx, iface.Name)
}

func auxiliaryIPv6Route(destination string) bool {
	address, err := netip.ParseAddr(destination)
	if err != nil {
		prefix, parseErr := netip.ParsePrefix(destination)
		if parseErr != nil || prefix.Bits() < 8 {
			return false
		}
		address = prefix.Addr()
		if address.IsLinkLocalUnicast() && prefix.Bits() < 10 {
			return false
		}
	}
	return address.Is6() && (address.IsLinkLocalUnicast() || address.IsMulticast())
}

func protectHostNetworkConfiguration(ctx context.Context, name string) error {
	if err := hostUsesIfupdown(ctx); err != nil {
		return err
	}
	for _, class := range []string{"auto", "hotplug"} {
		configured, err := run(ctx, "/usr/sbin/ifquery", "--list", "--allow="+class)
		if err != nil {
			return errors.Join(ErrUplinkUnsupported, err)
		}
		if slices.Contains(strings.Fields(configured), name) {
			return ErrUplinkProtected
		}
	}
	if _, err := run(ctx, "/usr/sbin/ifquery", name); err == nil {
		return ErrUplinkProtected
	} else if !strings.Contains(err.Error(), "unknown interface "+name) {
		return errors.Join(ErrUplinkUnsupported, err)
	}
	return nil
}

func hostUsesIfupdown(ctx context.Context) error {
	if _, err := run(ctx, "/usr/bin/systemctl", "is-active", "--quiet",
		"NetworkManager.service", "systemd-networkd.service"); err == nil {
		return ErrUplinkUnsupported
	} else {
		var status *exec.ExitError
		if !errors.As(err, &status) || (status.ExitCode() != 3 && status.ExitCode() != 4) {
			return errors.Join(ErrUplinkUnsupported, err)
		}
	}
	return nil
}

func readUplink(ctx context.Context, device UplinkDevice) (*UplinkBinding, error) {
	if err := CheckExistingSwitch(ctx); err != nil {
		return nil, err
	}
	iface, err := ovs(ctx, "--if-exists", "get", "Interface", device.Interface, "_uuid")
	if err != nil || iface == "" {
		return nil, err
	}
	bridge, err := ovs(ctx, "port-to-br", device.Interface)
	if err != nil || bridge != Switch {
		return nil, ErrUplinkProtected
	}
	raw, err := ovs(ctx, "--if-exists", "get", "Port", device.Interface, uplinkOwner, uplinkMAC, uplinkGroups, "vlan_mode", "tag", "trunks", uplinkDefault, "interfaces")
	if err != nil {
		return nil, err
	}
	values := ovsValues(raw)
	if len(values) != 8 || values[1] != device.MAC || strings.Trim(values[7], "[]") != iface ||
		(values[6] != "" && values[6] != "[]" && values[6] != "true") {
		return nil, ErrUplinkProtected
	}
	binding := UplinkBinding{Operation: values[0], Untagged: values[3] == "access", LANDefault: values[6] == "true"}
	for entry := range strings.SplitSeq(values[2], ";") {
		number, generation, ok := strings.Cut(entry, ":")
		vlan, err := strconv.ParseUint(number, 10, 16)
		if !ok || err != nil {
			return nil, ErrUplinkProtected
		}
		binding.Groups = append(binding.Groups, UplinkVLAN{VLAN: uint16(vlan), Generation: generation})
	}
	if !binding.Valid() {
		return nil, ErrUplinkProtected
	}
	mode, tag, trunks := uplinkSwitchSettings(binding)
	if values[3] != mode || values[4] != tag || strings.ReplaceAll(values[5], " ", "") != trunks {
		return nil, ErrUplinkProtected
	}
	return &binding, nil
}

func uplinkSwitchSettings(binding UplinkBinding) (mode, tag, trunks string) {
	if binding.Untagged {
		return "access", strconv.Itoa(int(binding.Groups[0].VLAN)), "[]"
	}
	return "trunk", "[]", "[" + uplinkVLANList(binding.Groups) + "]"
}

func uplinkVLANList(groups []UplinkVLAN) string {
	values := make([]string, len(groups))
	for i, group := range groups {
		values[i] = strconv.Itoa(int(group.VLAN))
	}
	return strings.Join(values, ",")
}

func uplinkGroupRecord(groups []UplinkVLAN) string {
	values := make([]string, len(groups))
	for i, group := range groups {
		values[i] = strconv.Itoa(int(group.VLAN)) + ":" + group.Generation
	}
	return strconv.Quote(strings.Join(values, ";"))
}

func validateUplinkGroups(ctx context.Context, port string, binding UplinkBinding) error {
	for _, group := range binding.Groups {
		if err := CheckVMGroup(GroupsDir, group.VLAN, group.Generation); err != nil {
			return errors.Join(ErrUplinkChanged, err)
		}
		configured, err := Group(GroupsDir, group.VLAN)
		if err != nil {
			return errors.Join(ErrUplinkChanged, err)
		}
		if configured.InternetSharing {
			return ErrUplinkVLANInUse
		}
	}
	if exists, err := switchExists(ctx); err != nil || !exists {
		return err
	}
	ports, err := ovs(ctx, "list-ports", Switch)
	if err != nil {
		return err
	}
	for name := range strings.FieldsSeq(ports) {
		if name == port {
			continue
		}
		raw, err := ovs(ctx, "--if-exists", "get", "Port", name, "vlan_mode", "tag", "trunks", uplinkDefault, portKey)
		if err != nil {
			return err
		}
		fields := ovsValues(raw)
		if len(fields) < 4 || len(fields) > 5 {
			return ErrUplinkChanged
		}
		if len(fields) == 5 && vmID.MatchString(fields[4]) && fields[0] == "access" {
			continue
		}
		if binding.LANDefault && fields[3] == "true" {
			return ErrUplinkDefaultInUse
		}
		trunks := strings.Split(strings.ReplaceAll(strings.Trim(fields[2], "[]"), " ", ""), ",")
		for _, group := range binding.Groups {
			vlan := strconv.Itoa(int(group.VLAN))
			if fields[1] == vlan || (fields[0] != "access" && (fields[2] == "[]" || slices.Contains(trunks, vlan))) {
				return ErrUplinkVLANInUse
			}
		}
	}
	return nil
}

func managedUplinkUsesVLAN(ctx context.Context, ports []string, vlan uint16) (bool, error) {
	number := strconv.Itoa(int(vlan))
	for _, name := range ports {
		raw, err := ovs(ctx, "--if-exists", "get", "Port", name, "vlan_mode", "tag", "trunks", uplinkOwner)
		if err != nil {
			return false, err
		}
		fields := ovsValues(raw)
		if len(fields) == 4 && uplinkOperation.MatchString(fields[3]) {
			trunks := strings.Split(strings.ReplaceAll(strings.Trim(fields[2], "[]"), " ", ""), ",")
			if fields[1] == number || (fields[0] != "access" && (fields[2] == "[]" || slices.Contains(trunks, number))) {
				return true, nil
			}
		}
	}
	return false, nil
}

func changeUplink(ctx context.Context, device UplinkDevice, before, after *UplinkBinding) error {
	name := device.Interface
	var args []string
	if before == nil {
		if err := ensureSwitch(ctx); err != nil {
			return err
		}
		args = []string{"--", "add-port", Switch, name}
	} else {
		mode, tag, trunks := uplinkSwitchSettings(*before)
		args = []string{"--", "wait-until", "Port", name, uplinkOwner + "=" + before.Operation,
			uplinkMAC + "=" + strconv.Quote(device.MAC), uplinkGroups + "=" + uplinkGroupRecord(before.Groups),
			"vlan_mode=" + mode, "tag=" + tag, "trunks=" + trunks}
		if before.LANDefault {
			args = append(args, uplinkDefault+"=true")
		}
	}
	if after == nil {
		args = append(args, "--", "del-port", Switch, name)
	} else {
		mode, tag, trunks := uplinkSwitchSettings(*after)
		args = append(args, "--", "set", "Port", name, uplinkOwner+"="+after.Operation,
			uplinkMAC+"="+strconv.Quote(device.MAC), uplinkGroups+"="+uplinkGroupRecord(after.Groups),
			"vlan_mode="+mode, "tag="+tag, "trunks="+trunks)
		if after.LANDefault {
			args = append(args, uplinkDefault+"=true")
		} else if before != nil && before.LANDefault {
			args = append(args, "--", "remove", "Port", name, "external_ids", uplinkDefaultKey)
		}
	}
	_, err := ovs(ctx, args...)
	return err
}

func verifyUplink(ctx context.Context, device UplinkDevice, expected *UplinkBinding) error {
	observed, err := readUplink(ctx, device)
	if err != nil || !sameUplink(observed, expected) {
		return errors.Join(ErrUplinkChanged, err)
	}
	if expected != nil {
		raw, err := ovs(ctx, "get", "Interface", device.Interface, "ofport")
		port, parseErr := strconv.Atoi(raw)
		if err != nil || parseErr != nil || port <= 0 {
			return errors.Join(errors.New("Open vSwitch did not activate the guest uplink"), err)
		}
	}
	return nil
}

func confirmUplink(ctx context.Context, device UplinkDevice, binding *UplinkBinding) error {
	if err := verifyUplink(ctx, device, binding); err != nil || binding == nil {
		return err
	}
	iface, err := net.InterfaceByName(device.Interface)
	if err != nil || uplinkDevice(*iface) != device {
		return errors.Join(ErrUplinkChanged, err)
	}
	if iface.Flags&net.FlagUp != 0 {
		return nil
	}
	// Modify the approved OpenFlow port so the switch validates its hardware identity.
	_, activateErr := run(ctx, "/usr/bin/ovs-ofctl", "--timeout=3", "mod-port", Switch, device.Interface, "up")
	iface, err = net.InterfaceByName(device.Interface)
	if err != nil || uplinkDevice(*iface) != device {
		return errors.Join(ErrUplinkUnconfirmed, activateErr, err)
	}
	if iface.Flags&net.FlagUp == 0 {
		return errors.Join(errors.New("Open vSwitch did not enable the approved guest uplink"), activateErr)
	}
	return nil
}

func restoreUplink(ctx context.Context, plan UplinkPlan, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	iface, err := net.InterfaceByName(plan.Device.Interface)
	if err != nil || uplinkDevice(*iface) != plan.Device {
		return errors.Join(ErrUplinkUnconfirmed, cause, err)
	}
	current, err := readUplink(ctx, plan.Device)
	if err == nil && sameUplink(current, plan.Before) {
		if err := verifyUplink(ctx, plan.Device, plan.Before); err != nil {
			return errors.Join(ErrUplinkUnconfirmed, cause, err)
		}
		return cause
	}
	if err == nil && sameUplink(current, plan.After) {
		err = verifyDedicatedInterface(ctx, *iface, current != nil)
		if err == nil {
			err = changeUplink(ctx, plan.Device, current, plan.Before)
		}
		if err == nil {
			err = verifyUplink(ctx, plan.Device, plan.Before)
		}
	} else if err == nil {
		err = ErrUplinkChanged
	}
	if err != nil {
		return errors.Join(ErrUplinkUnconfirmed, cause, err)
	}
	return cause
}
