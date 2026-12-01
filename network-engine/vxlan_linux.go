package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const vxlanOwner = "external_ids:bbhyper-vxlan"

func PreviewVXLAN(ctx context.Context, vlan uint16, desired *VXLAN) (VXLANPreview, error) {
	if vlan < 2 || vlan > MaxVLAN || (desired != nil && !desired.Valid()) {
		return VXLANPreview{}, errors.New("invalid VXLAN, VLAN or tunnel addresses")
	}
	var preview VXLANPreview
	err := WithGroupLock(ctx, GroupsDir, func() error {
		group, err := Group(GroupsDir, vlan)
		if err != nil {
			return err
		}
		if err := CheckExistingSwitch(ctx); err != nil {
			return err
		}
		current, err := readVXLAN(ctx, group)
		if err != nil {
			return err
		}
		preview.VXLANPlan = VXLANPlan{VLAN: vlan, Generation: group.Generation, Before: current, After: desired}
		if !preview.Valid() {
			return fmt.Errorf("%w: this VLAN has no managed VXLAN to remove", ErrVXLANRejected)
		}
		if desired != nil {
			preview.Underlay, err = validateVXLAN(ctx, group, *desired)
			if err != nil && ctx.Err() == nil {
				err = errors.Join(ErrVXLANRejected, err)
			}
		}
		return err
	})
	return preview, err
}

func ApplyVXLAN(ctx context.Context, plan VXLANPlan) (VXLANPlan, error) {
	if !plan.Valid() {
		return VXLANPlan{}, errors.New("invalid VXLAN plan")
	}
	err := WithGroupLock(ctx, GroupsDir, func() error {
		group, err := Group(GroupsDir, plan.VLAN)
		if errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrVXLANRejected, err)
		}
		if err != nil {
			return err
		}
		if group.Generation != plan.Generation {
			return fmt.Errorf("%w: the port group was replaced after preview", ErrVXLANRejected)
		}
		return withLock(ctx, ovsLockPath(), func() error {
			return applyVXLAN(ctx, group, plan)
		})
	})
	return plan.Inverse(), err
}

func applyVXLAN(ctx context.Context, group PortGroup, plan VXLANPlan) error {
	if err := CheckExistingSwitch(ctx); err != nil {
		return err
	}
	current, err := readVXLAN(ctx, group)
	if err != nil {
		return err
	}
	if sameVXLAN(current, plan.After) {
		return verifyVXLAN(ctx, group, plan.After)
	}
	if !sameVXLAN(current, plan.Before) {
		return fmt.Errorf("%w: the configuration changed after preview", ErrVXLANRejected)
	}
	if plan.After != nil {
		if _, err := validateVXLAN(ctx, group, *plan.After); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.Join(ErrVXLANRejected, err)
		}
	}
	if err := changeVXLAN(ctx, group, current, plan.After); err != nil {
		return rollbackFailedVXLAN(ctx, group, current, plan.After, err)
	}
	if err := verifyVXLAN(ctx, group, plan.After); err != nil {
		return rollbackFailedVXLAN(ctx, group, current, plan.After, err)
	}
	return nil
}

func rollbackFailedVXLAN(ctx context.Context, group PortGroup, before, attempted *VXLAN, cause error) error {
	if err := restoreVXLAN(ctx, group, before, attempted); err != nil {
		return errors.Join(cause, err)
	}
	return errors.Join(ErrVXLANRejected, cause)
}

func restoreVXLAN(ctx context.Context, group PortGroup, before, attempted *VXLAN) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	current, err := readVXLAN(ctx, group)
	if err == nil && sameVXLAN(current, before) {
		return verifyVXLAN(ctx, group, before)
	}
	if err == nil && !sameVXLAN(current, attempted) {
		return errors.New("VXLAN rollback was stopped because the current configuration changed")
	}
	if err == nil {
		err = changeVXLAN(ctx, group, current, before)
	}
	if err == nil {
		err = verifyVXLAN(ctx, group, before)
	}
	if err != nil {
		return fmt.Errorf("verify VXLAN rollback: %w", err)
	}
	return nil
}

func vxlanName(vlan uint16) string { return "bbx" + strconv.Itoa(int(vlan)) }

func readVXLAN(ctx context.Context, group PortGroup) (*VXLAN, error) {
	name := vxlanName(group.VLAN)
	found, err := ovs(ctx, "--if-exists", "get", "Port", name, "name")
	if err != nil || found == "" {
		return nil, err
	}
	bridge, err := ovs(ctx, "port-to-br", name)
	if err != nil || bridge != Switch {
		return nil, errors.New("the VXLAN port name belongs to another virtual switch")
	}
	port, err := ovs(ctx, "get", "Port", name, vxlanOwner, "vlan_mode", "tag")
	if err != nil {
		return nil, err
	}
	expected := []string{group.Generation, "access", strconv.Itoa(int(group.VLAN))}
	if !slices.Equal(ovsValues(port), expected) {
		return nil, errors.New("the VXLAN port has incompatible ownership or VLAN settings")
	}
	values, err := ovs(ctx, "--format=json", "--columns=type,options", "list", "Interface", name)
	if err != nil {
		return nil, err
	}
	return decodeVXLAN(values)
}

func decodeVXLAN(value string) (*VXLAN, error) {
	var table struct {
		Headings []string            `json:"headings"`
		Data     [][]json.RawMessage `json:"data"`
	}
	invalid := errors.New("the existing VXLAN settings cannot be managed")
	if err := json.Unmarshal([]byte(value), &table); err != nil || !slices.Equal(table.Headings, []string{"type", "options"}) ||
		len(table.Data) != 1 || len(table.Data[0]) != 2 || string(table.Data[0][0]) != `"vxlan"` {
		return nil, invalid
	}
	var encoded []json.RawMessage
	var pairs [][]string
	if err := json.Unmarshal(table.Data[0][1], &encoded); err != nil || len(encoded) != 2 || string(encoded[0]) != `"map"` ||
		json.Unmarshal(encoded[1], &pairs) != nil || len(pairs) != 5 {
		return nil, invalid
	}
	options := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		if len(pair) != 2 {
			return nil, invalid
		}
		options[pair[0]] = pair[1]
	}
	vni, keyErr := strconv.ParseUint(options["key"], 10, 24)
	local, localErr := netip.ParseAddr(options["local_ip"])
	peer, peerErr := netip.ParseAddr(options["remote_ip"])
	binding := VXLAN{VNI: uint32(vni), Local: local, Peer: peer}
	if keyErr != nil || localErr != nil || peerErr != nil || !binding.Valid() ||
		options["df_default"] != "true" || options["dst_port"] != "4789" {
		return nil, invalid
	}
	return &binding, nil
}

func ovsValues(output string) []string {
	fields := strings.Split(output, "\n")
	for i := range fields {
		fields[i] = strings.Trim(fields[i], `"`)
	}
	return fields
}

func changeVXLAN(ctx context.Context, group PortGroup, before, after *VXLAN) error {
	name := vxlanName(group.VLAN)
	if after == nil {
		_, err := ovs(ctx, "del-port", Switch, name)
		return err
	}
	if err := ensureSwitch(ctx); err != nil {
		return err
	}
	var args []string
	if before == nil {
		args = append(args, "--", "add-port", Switch, name, "--", "set", "Port", name,
			"vlan_mode=access", "tag="+strconv.Itoa(int(group.VLAN)), vxlanOwner+"="+group.Generation)
	}
	args = append(args, "--", "set", "Interface", name, "type=vxlan", "options:key="+strconv.Itoa(int(after.VNI)),
		"options:local_ip="+after.Local.String(), "options:remote_ip="+after.Peer.String(), "options:df_default=true", "options:dst_port=4789")
	_, err := ovs(ctx, args...)
	return err
}

func verifyVXLAN(ctx context.Context, group PortGroup, expected *VXLAN) error {
	current, err := readVXLAN(ctx, group)
	if err != nil || !sameVXLAN(current, expected) {
		return errors.Join(errors.New("the active VXLAN configuration could not be verified"), err)
	}
	if expected == nil {
		return nil
	}
	port, err := ovs(ctx, "get", "Interface", vxlanName(group.VLAN), "ofport")
	if number, parseErr := strconv.Atoi(port); err != nil || parseErr != nil || number <= 0 {
		return errors.Join(errors.New("Open vSwitch did not activate the VXLAN port"), err)
	}
	return nil
}

func validateVXLAN(ctx context.Context, group PortGroup, binding VXLAN) (*VXLANUnderlay, error) {
	route, err := vxlanRoute(ctx, binding)
	if err != nil {
		return nil, err
	}
	if exists, err := switchExists(ctx); err != nil || !exists {
		return route, err
	}
	ports, err := ovs(ctx, "list-ports", Switch)
	if err != nil {
		return nil, err
	}
	vni, err := ovs(ctx, "--no-heading", "--data=bare", "--columns=name", "find", "Interface",
		"type=vxlan", "options:key="+strconv.Itoa(int(binding.VNI)))
	if err != nil {
		return nil, err
	}
	names := strings.Split(ports, "\n")
	for name := range strings.SplitSeq(vni, "\n") {
		if name != "" && name != vxlanName(group.VLAN) && slices.Contains(names, name) {
			return nil, errors.New("this VXLAN VNI is already assigned to another port group")
		}
	}
	return route, nil
}

func vxlanRoute(ctx context.Context, binding VXLAN) (*VXLANUnderlay, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var local bool
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err != nil {
			continue
		}
		if prefix.Addr() == binding.Peer {
			return nil, errors.New("the VXLAN peer address is assigned to this host")
		}
		local = local || prefix.Addr() == binding.Local
	}
	if !local {
		return nil, errors.New("the VXLAN source address is not assigned to this host")
	}
	output, err := run(ctx, "/usr/sbin/ip", "-j", "route", "get", binding.Peer.String(), "from", binding.Local.String())
	if err != nil {
		return nil, err
	}
	var routes []struct {
		Dev     string `json:"dev"`
		MTU     int    `json:"mtu"`
		Metrics []struct {
			MTU int `json:"mtu"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal([]byte(output), &routes); err != nil || len(routes) != 1 || routes[0].Dev == "" {
		return nil, errors.New("the VXLAN peer route could not be verified")
	}
	iface, err := net.InterfaceByName(routes[0].Dev)
	if err != nil {
		return nil, err
	}
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Name == Switch ||
		strings.HasPrefix(iface.Name, "bbv") || strings.HasPrefix(iface.Name, "bbx") {
		return nil, errors.New("provide a reachable VXLAN peer over an external underlay interface")
	}
	mtu := iface.MTU
	if routes[0].MTU > 0 {
		mtu = min(mtu, routes[0].MTU)
	}
	for _, metric := range routes[0].Metrics {
		if metric.MTU > 0 {
			mtu = min(mtu, metric.MTU)
		}
	}
	required := 1550
	if binding.Local.Is6() {
		required = 1570
	}
	if mtu < required {
		return nil, fmt.Errorf("VXLAN underlay MTU is %d on %s and must be at least %d for 1500-byte guests", mtu, iface.Name, required)
	}
	return &VXLANUnderlay{Interface: iface.Name, MTU: mtu}, nil
}
