package network

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// CheckVMGuestUplinks observes the managed physical uplinks used by these VM
// ports. The returned bitmask identifies the VM slots that need such an uplink.
func CheckVMGuestUplinks(ctx context.Context, ports []VMPort) (uint16, error) {
	if !slices.ContainsFunc(ports, func(port VMPort) bool { return port.VLAN > 1 }) {
		return 0, nil
	}
	if exists, err := switchExists(ctx); err != nil || !exists {
		return 0, err
	}
	if err := checkSwitch(ctx); err != nil {
		return 0, err
	}
	names, err := ovs(ctx, "list-ports", Switch)
	if err != nil {
		return 0, err
	}
	managed, err := configuredGuestUplinks(ctx, strings.Fields(names))
	if err != nil {
		return 0, err
	}
	var slots uint16
	for name, groups := range managed {
		var used uint16
		for _, port := range ports {
			if slices.ContainsFunc(groups, func(group UplinkVLAN) bool { return group.VLAN == port.VLAN }) {
				used |= uint16(1) << port.Slot
			}
		}
		if used == 0 {
			continue
		}
		if used&slots != 0 {
			return 0, fmt.Errorf("%w: overlapping guest uplinks", ErrGuestUplinkUnavailable)
		}
		if err := checkGuestUplink(ctx, name, groups, used, ports); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", ErrGuestUplinkUnavailable, name, err)
		}
		slots |= used
	}
	return slots, nil
}

func configuredGuestUplinks(ctx context.Context, names []string) (map[string][]UplinkVLAN, error) {
	const owner = "bbhyper-guest-uplink"
	const groups = "bbhyper-uplink-groups"
	raw, err := ovs(ctx, "--format=json", "--columns=name,external_ids", "list", "Port")
	if err != nil {
		return nil, err
	}
	var ports struct {
		Headings []string            `json:"headings"`
		Data     [][]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &ports); err != nil || !slices.Equal(ports.Headings, []string{"name", "external_ids"}) {
		return nil, fmt.Errorf("%w: unexpected switch port data", ErrGuestUplinkUnavailable)
	}
	managed := make(map[string][]UplinkVLAN)
	for _, row := range ports.Data {
		var name string
		if len(row) != 2 || json.Unmarshal(row[0], &name) != nil {
			return nil, fmt.Errorf("%w: unexpected switch port name", ErrGuestUplinkUnavailable)
		}
		if !slices.Contains(names, name) {
			continue
		}
		var value []json.RawMessage
		var pairs [][2]string
		if json.Unmarshal(row[1], &value) != nil || len(value) != 2 || string(value[0]) != `"map"` ||
			json.Unmarshal(value[1], &pairs) != nil {
			return nil, fmt.Errorf("%w: unexpected switch port properties", ErrGuestUplinkUnavailable)
		}
		binding := UplinkBinding{}
		var record string
		for _, pair := range pairs {
			switch pair[0] {
			case owner:
				binding.Operation = pair[1]
			case groups:
				record = pair[1]
			}
		}
		if binding.Operation == "" && record == "" {
			continue
		}
		binding.Groups = parseUplinkGroups(record)
		if !binding.Valid() {
			return nil, fmt.Errorf("%w: invalid managed guest uplink %s", ErrGuestUplinkUnavailable, name)
		}
		managed[name] = binding.Groups
	}
	return managed, nil
}

func checkGuestUplink(ctx context.Context, name string, groups []UplinkVLAN, slots uint16, ports []VMPort) error {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	if iface.Flags&net.FlagUp == 0 {
		return fmt.Errorf("the device is down")
	}
	carrier, err := os.ReadFile(filepath.Join("/sys/class/net", name, "carrier"))
	if err != nil || strings.TrimSpace(string(carrier)) != "1" {
		return fmt.Errorf("the device has no carrier")
	}
	binding, err := readUplink(ctx, uplinkDevice(*iface))
	if err != nil {
		return err
	}
	if binding == nil || !slices.Equal(binding.Groups, groups) {
		return ErrUplinkChanged
	}
	for _, port := range ports {
		if slots&(uint16(1)<<port.Slot) != 0 &&
			!slices.Contains(binding.Groups, UplinkVLAN{VLAN: port.VLAN, Generation: port.Generation}) {
			return ErrUplinkChanged
		}
	}
	value, err := ovs(ctx, "--if-exists", "get", "Interface", name, "ofport")
	if err != nil {
		return err
	}
	ofport, err := strconv.Atoi(value)
	if err != nil || ofport <= 0 {
		return fmt.Errorf("the switch has not created a forwarding port")
	}
	return nil
}
