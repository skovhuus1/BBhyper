package network

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
)

const sharedLANOwner = "external_ids:bbhyper-shared-management"

func sharedLANPortOwner(ctx context.Context, name string) (string, error) {
	raw, err := ovs(ctx, "--if-exists", "get", "Port", name, sharedLANOwner)
	if err != nil {
		return "", err
	}
	values := ovsValues(raw)
	if len(values) == 1 && uplinkOperation.MatchString(values[0]) {
		return values[0], nil
	}
	if raw == "" || raw == "[]" {
		return "", nil
	}
	return "", ErrUplinkProtected
}

// A pending port reserves the OVS default slot while management moves. New
// guests should only see it as the default after confirmation is durable.
func availableLANDefault(ctx context.Context, name string, binding UplinkBinding) bool {
	owner, err := sharedLANPortOwner(ctx, name)
	if err != nil {
		return false
	}
	if owner == "" {
		return true
	}
	record, err := readSharedLANTransaction()
	return err == nil && record.Status == "confirmed" && record.ID == owner &&
		record.ID == binding.Operation && record.Plan.Device.Interface == name &&
		len(binding.Groups) == 1 && record.Plan.PortGroup == binding.Groups[0]
}

func verifySharedPhysicalIdentity(plan SharedLANPlan) error {
	name := plan.Device.Interface
	iface, err := net.InterfaceByName(name)
	if err != nil || !physicalEthernet(name) || iface.HardwareAddr.String() != plan.Device.MAC ||
		iface.MTU != plan.Device.MTU {
		return errors.Join(ErrUplinkChanged, err)
	}
	return nil
}

func attachSharedLAN(ctx context.Context, record sharedLANTransaction) error {
	physical := record.Plan.Device.Interface
	if err := verifySharedPhysicalIdentity(record.Plan); err != nil {
		return err
	}
	binding := UplinkBinding{
		Operation: record.ID, Groups: []UplinkVLAN{record.Plan.PortGroup}, Untagged: true, LANDefault: true,
	}
	return WithGroupLock(ctx, GroupsDir, func() error {
		return withLock(ctx, ovsLockPath(), func() error {
			if err := ensureSwitch(ctx); err != nil {
				return err
			}
			owner, err := sharedLANPortOwner(ctx, physical)
			if err != nil {
				return err
			}
			internalOwner, err := sharedLANPortOwner(ctx, sharedManagementInterface)
			if err != nil {
				return err
			}
			switch {
			case owner == record.ID && internalOwner == record.ID:
				if err := CheckVMGroup(GroupsDir, record.Plan.PortGroup.VLAN, record.Plan.PortGroup.Generation); err != nil {
					return err
				}
				if err := verifyUplink(ctx, record.Plan.Device, &binding); err != nil {
					return err
				}
				device, err := ovs(ctx, "port-to-br", sharedManagementInterface)
				if err != nil || device != Switch {
					return errors.Join(ErrUplinkProtected, err)
				}
				raw, err := ovs(ctx, "get", "Port", sharedManagementInterface, "vlan_mode", "tag", "trunks")
				if err != nil || raw != "access\n"+strconv.Itoa(int(record.Plan.PortGroup.VLAN))+"\n[]" {
					return errors.Join(ErrUplinkProtected, err)
				}
			case owner == "" && internalOwner == "":
				if err := validateUplinkGroups(ctx, physical, binding); err != nil {
					return err
				}
				// Add both endpoints in one OVSDB transaction. An existing port
				// owned by another operation makes add-port fail atomically.
				vlan := "tag=" + strconv.Itoa(int(record.Plan.PortGroup.VLAN))
				_, err := ovs(ctx, "--", "add-port", Switch, physical,
					"--", "set", "Port", physical, vlan, "vlan_mode=access",
					sharedLANOwner+"="+record.ID, uplinkOwner+"="+record.ID,
					uplinkGroups+"="+uplinkGroupRecord(binding.Groups),
					uplinkMAC+"="+strconv.Quote(record.Plan.Device.MAC), uplinkDefault+"=true",
					"--", "add-port", Switch, sharedManagementInterface,
					"--", "set", "Port", sharedManagementInterface, vlan, "vlan_mode=access", sharedLANOwner+"="+record.ID,
					"--", "set", "Interface", sharedManagementInterface, "type=internal",
					"mac="+strconv.Quote(record.Plan.Device.MAC),
					"mtu_request="+strconv.Itoa(record.Plan.Device.MTU))
				if err != nil {
					return err
				}
			default:
				return ErrUplinkProtected
			}
			if _, err := run(ctx, "/usr/sbin/ip", "link", "set", "dev", physical, "up"); err != nil {
				return err
			}
			iface, err := net.InterfaceByName(sharedManagementInterface)
			if err != nil || iface.HardwareAddr.String() != record.Plan.Device.MAC || iface.MTU != record.Plan.Device.MTU {
				return errors.Join(ErrUplinkUnconfirmed, err)
			}
			return verifyUplink(ctx, record.Plan.Device, &binding)
		})
	})
}

func detachSharedLAN(ctx context.Context, record sharedLANTransaction) error {
	return WithGroupLock(ctx, GroupsDir, func() error {
		return withLock(ctx, ovsLockPath(), func() error {
			var args []string
			for _, name := range []string{sharedManagementInterface, record.Plan.Device.Interface} {
				raw, err := ovs(ctx, "--if-exists", "get", "Port", name, "_uuid")
				if err != nil {
					return err
				}
				if raw == "" {
					continue
				}
				owner, err := sharedLANPortOwner(ctx, name)
				if err != nil || owner != record.ID {
					return errors.Join(ErrUplinkProtected, err)
				}
				args = append(args, "--", "wait-until", "Port", name, sharedLANOwner+"="+record.ID,
					"--", "del-port", Switch, name)
			}
			if len(args) == 0 {
				return nil
			}
			_, err := ovs(ctx, args...)
			return err
		})
	})
}

func verifySharedLANRoute(ctx context.Context, plan SharedLANPlan, device string) error {
	iface, err := net.InterfaceByName(device)
	if err != nil {
		return err
	}
	raw, err := ovs(ctx, "--if-exists", "get", "Port", device, "_uuid")
	if err != nil || (device == sharedManagementInterface) != (raw != "") {
		return errors.Join(ErrUplinkUnconfirmed, err)
	}
	if iface.HardwareAddr.String() != plan.Device.MAC {
		return ErrUplinkUnconfirmed
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return err
	}
	for _, expected := range plan.Addresses {
		if !slices.ContainsFunc(addresses, func(address net.Addr) bool {
			actual, err := netip.ParsePrefix(address.String())
			return err == nil && actual == expected
		}) {
			return ErrUplinkUnconfirmed
		}
	}
	gateway, actual, err := sharedLANDefaultRoute(ctx)
	if err != nil || gateway != plan.Gateway || actual != device {
		return errors.Join(ErrUplinkUnconfirmed, err)
	}
	return nil
}
