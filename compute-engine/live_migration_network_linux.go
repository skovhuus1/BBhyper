//go:build linux

package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
)

const migrationNetworkCheckLifetime = 10 * time.Second

func migrationSocketControl(device string) func(string, string, syscall.RawConn) error {
	if device == "" {
		return nil
	}
	return func(_, _ string, conn syscall.RawConn) error {
		var bindErr error
		if err := conn.Control(func(fd uintptr) { bindErr = unix.BindToDevice(int(fd), device) }); err != nil {
			return err
		}
		return bindErr
	}
}

// LiveMigrationNetworkProbe accepts an authenticated connection without
// preparing a VM, writing ownership, or handing the connection to QEMU.
type LiveMigrationNetworkProbe struct {
	check    LiveMigrationNetworkCheck
	offer    LiveMigrationPeerOffer
	listener *net.TCPListener
}

func (probe *LiveMigrationNetworkProbe) Offer() LiveMigrationPeerOffer { return probe.offer }

func (probe *LiveMigrationNetworkProbe) Wait(ctx context.Context) error {
	file, err := acceptMigrationSocket(ctx, probe.listener, probe.offer, probe.check.Network.Source.Address, probe.check.binding())
	if err != nil {
		return err
	}
	return file.Close()
}

func ListenLiveMigrationNetwork(ctx context.Context, check LiveMigrationNetworkCheck) (*LiveMigrationNetworkProbe, error) {
	if err := authorizeLiveMigrationNetworkCheck(ctx, check, true); err != nil {
		return nil, err
	}
	return listenLiveMigrationNetwork(ctx, check)
}

func listenLiveMigrationNetwork(ctx context.Context, check LiveMigrationNetworkCheck) (*LiveMigrationNetworkProbe, error) {
	endpoint := check.Network.Destination
	if err := checkMigrationLink(ctx, endpoint); err != nil {
		return nil, err
	}
	listener, offer, err := listenMigrationSocket(ctx, endpoint.Address, endpoint.Interface, check.Binding(), migrationNetworkCheckLifetime)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLiveMigrationNetworkAddress, err)
	}
	return &LiveMigrationNetworkProbe{check: check, offer: offer, listener: listener}, nil
}

func CheckLiveMigrationNetwork(ctx context.Context, check LiveMigrationNetworkCheck, offer LiveMigrationPeerOffer) error {
	if !check.ValidOffer(offer) {
		return ErrLiveMigrationPeer
	}
	if err := authorizeLiveMigrationNetworkCheck(ctx, check, false); err != nil {
		return err
	}
	return checkLiveMigrationNetwork(ctx, check, offer)
}

func checkLiveMigrationNetwork(ctx context.Context, check LiveMigrationNetworkCheck, offer LiveMigrationPeerOffer) error {
	endpoint := check.Network.Source
	if err := checkMigrationLink(ctx, endpoint); err != nil {
		return err
	}
	file, err := dialMigrationSocket(ctx, offer, endpoint.Address, endpoint.Interface, check.binding())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLiveMigrationNetworkDown, err)
	}
	return file.Close()
}

func authorizeLiveMigrationNetworkCheck(ctx context.Context, check LiveMigrationNetworkCheck, receiving bool) error {
	if !check.Valid() {
		return ErrLiveMigrationPeer
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	return cluster.ConfirmHostLiveMigrationInspection(ctx, ownershipDirectory, node, check.Preparation.Handoff, receiving)
}

func checkMigrationLink(ctx context.Context, endpoint LiveMigrationNetworkEndpoint) error {
	if !endpoint.Valid() {
		return ErrLiveMigrationNetworkAddress
	}
	link, err := net.InterfaceByName(endpoint.Interface)
	if err != nil || link.Flags&net.FlagUp == 0 {
		return ErrLiveMigrationNetworkAddress
	}
	addresses, err := link.Addrs()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLiveMigrationNetworkAddress, err)
	}
	hasAddress := false
	for _, address := range addresses {
		configured, err := netip.ParsePrefix(address.String())
		if err == nil && configured.Addr().Unmap() == endpoint.Address {
			hasAddress = true
			break
		}
	}
	if !hasAddress {
		return ErrLiveMigrationNetworkAddress
	}
	if link.MTU != int(endpoint.MTU) {
		return ErrLiveMigrationNetworkMTU
	}
	details, err := migrationLinkDetails(ctx, "dev", endpoint.Interface)
	if err != nil {
		return err
	}
	if len(details) != 1 || details[0].Index != link.Index {
		return ErrLiveMigrationNetworkVLAN
	}
	if vlan, supported := details[0].vlan(); supported && endpoint.VLAN == vlan {
		return nil
	}
	return ErrLiveMigrationNetworkVLAN
}

type migrationLinkDetail struct {
	Index int    `json:"ifindex"`
	Name  string `json:"ifname"`
	Info  struct {
		Kind string `json:"info_kind"`
		Data struct {
			VLAN     uint16 `json:"id"`
			Protocol string `json:"protocol"`
		} `json:"info_data"`
	} `json:"linkinfo"`
}

func (link migrationLinkDetail) vlan() (uint16, bool) {
	if link.Info.Kind != "vlan" {
		return 0, true
	}
	id := link.Info.Data.VLAN
	return id, link.Info.Data.Protocol == "802.1Q" && id > 0 && id <= 4094
}

func migrationLinkDetails(ctx context.Context, selector ...string) ([]migrationLinkDetail, error) {
	args := append([]string{"-details", "-json", "link", "show"}, selector...)
	output, err := exec.CommandContext(ctx, "/usr/sbin/ip", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLiveMigrationNetworkVLAN, err)
	}
	var links []migrationLinkDetail
	if err := json.Unmarshal(output, &links); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLiveMigrationNetworkVLAN, err)
	}
	return links, nil
}

// LiveMigrationNetworkEndpoints describes addresses already assigned to live
// links. Choosing an endpoint does not change host networking.
func LiveMigrationNetworkEndpoints(ctx context.Context) ([]LiveMigrationNetworkEndpoint, error) {
	links, err := migrationLinkDetails(ctx)
	if err != nil {
		return nil, err
	}
	endpoints := []LiveMigrationNetworkEndpoint{}
	for _, detail := range links {
		vlan, supported := detail.vlan()
		if !supported {
			continue
		}
		link, err := net.InterfaceByIndex(detail.Index)
		if err != nil || link.Name != detail.Name || link.Flags&net.FlagUp == 0 || link.MTU < 576 || link.MTU > 65535 {
			continue
		}
		addresses, err := link.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err != nil {
				continue
			}
			endpoint := LiveMigrationNetworkEndpoint{
				Address: prefix.Addr().Unmap(), Interface: link.Name, VLAN: vlan, MTU: uint16(link.MTU),
			}
			if endpoint.Valid() {
				endpoints = append(endpoints, endpoint)
			}
		}
	}
	return endpoints, nil
}
