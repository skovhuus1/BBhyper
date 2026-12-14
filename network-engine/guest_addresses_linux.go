package network

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

const guestIPLifetime = 5 * time.Minute

type GuestAddressMonitor struct {
	mu      sync.Mutex
	ports   map[int]*guestAddressPort
	lanVLAN uint16
	lanIPs  map[string][]netip.Addr
}

type guestAddressPort struct {
	id        string
	addresses map[netip.Addr]time.Time
	cancel    context.CancelFunc
}

func (monitor *GuestAddressMonitor) Run(ctx context.Context) {
	discovery := time.NewTicker(2 * time.Second)
	defer discovery.Stop()
	neighbors := time.NewTicker(10 * time.Second)
	defer neighbors.Stop()
	defer func() {
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		for _, port := range monitor.ports {
			port.cancel()
		}
		monitor.ports = nil
		monitor.lanIPs = nil
	}()
	monitor.refreshPorts(ctx)
	monitor.refreshLAN(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-discovery.C:
			monitor.refreshPorts(ctx)
		case <-neighbors.C:
			monitor.refreshLAN(ctx)
		}
	}
}

// Addresses returns recent IP observations for the currently attached TAP.
func (monitor *GuestAddressMonitor) Addresses(portID string, index int, vlan uint16) []string {
	if monitor == nil || index <= 0 || vlan == 0 {
		return nil
	}
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	port := monitor.ports[index]
	now := time.Now()
	var values []netip.Addr
	var captured4, captured6 bool
	if port != nil && port.id == portID {
		for address, observed := range port.addresses {
			if now.Sub(observed) < guestIPLifetime {
				values = append(values, address)
				captured4 = captured4 || address.Is4()
				captured6 = captured6 || address.Is6()
			}
		}
	}
	if monitor.lanVLAN == vlan {
		for _, address := range monitor.lanIPs[MAC(portID)] {
			if address.Is4() && !captured4 || address.Is6() && !captured6 {
				values = append(values, address)
			}
		}
	}
	return observedGuestIPs(values)
}

func (monitor *GuestAddressMonitor) refreshPorts(ctx context.Context) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return
	}
	attached := make(map[int]string)
	for _, tap := range interfaces {
		if tap.Flags&net.FlagUp == 0 || !strings.HasPrefix(tap.Name, "bbv") {
			continue
		}
		value, err := os.ReadFile(filepath.Join("/sys/class/net", tap.Name, "ifalias"))
		portID, ok := strings.CutPrefix(strings.TrimSpace(string(value)), "bbhyper:")
		if err == nil && ok && vmID.MatchString(portID) && tap.Name == TapName(portID) {
			attached[tap.Index] = portID
		}
	}
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	if monitor.ports == nil {
		monitor.ports = make(map[int]*guestAddressPort)
	}
	for index, port := range monitor.ports {
		if attached[index] != port.id {
			port.cancel()
			delete(monitor.ports, index)
		}
	}
	for index, portID := range attached {
		if monitor.ports[index] != nil {
			continue
		}
		capture, err := openGuestAddressSocket(index, portID)
		if err != nil {
			continue
		}
		watcher, cancel := context.WithCancel(ctx)
		port := &guestAddressPort{id: portID, addresses: make(map[netip.Addr]time.Time), cancel: cancel}
		monitor.ports[index] = port
		go monitor.readPort(watcher, index, port, capture)
	}
}

func openGuestAddressSocket(index int, portID string) (*os.File, error) {
	hardware, err := net.ParseMAC(MAC(portID))
	if err != nil {
		return nil, err
	}
	// Create the socket with protocol zero until the filter is installed and
	// the socket is bound to the guest TAP. Unrelated interfaces are excluded.
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = unix.Close(fd)
		}
	}()
	if err := unix.SetsockoptInt(fd, unix.SOL_PACKET, unix.PACKET_IGNORE_OUTGOING, 1); err != nil {
		return nil, err
	}
	program, err := bpf.Assemble(guestAddressFilter(hardware))
	if err != nil {
		return nil, err
	}
	instructions := make([]unix.SockFilter, len(program))
	for i, instruction := range program {
		instructions[i] = unix.SockFilter{Code: instruction.Op, Jt: instruction.Jt, Jf: instruction.Jf, K: instruction.K}
	}
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER,
		&unix.SockFprog{Len: uint16(len(instructions)), Filter: &instructions[0]}); err != nil {
		return nil, err
	}
	var ethernetAll [2]byte
	binary.BigEndian.PutUint16(ethernetAll[:], unix.ETH_P_ALL)
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: binary.NativeEndian.Uint16(ethernetAll[:]), Ifindex: index}); err != nil {
		return nil, err
	}
	closeOnError = false
	return os.NewFile(uintptr(fd), TapName(portID)), nil
}

// Only admit guest ARP, ICMP and TCP connection headers. The capture length
// ends at the source-address fields used by guestFrameAddress.
func guestAddressFilter(hardware net.HardwareAddr) []bpf.Instruction {
	return []bpf.Instruction{
		bpf.LoadAbsolute{Off: 6, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: binary.BigEndian.Uint32(hardware[:4]), SkipTrue: 1},
		bpf.RetConstant{},
		bpf.LoadAbsolute{Off: 10, Size: 2},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: uint32(binary.BigEndian.Uint16(hardware[4:])), SkipTrue: 1},
		bpf.RetConstant{},
		bpf.LoadAbsolute{Off: 12, Size: 2},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.ETH_P_ARP, SkipFalse: 1},
		bpf.RetConstant{Val: 32},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.ETH_P_IP, SkipFalse: 9},
		bpf.LoadAbsolute{Off: 23, Size: 1},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_ICMP, SkipFalse: 1},
		bpf.RetConstant{Val: 30},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_TCP, SkipFalse: 4},
		bpf.LoadMemShift{Off: 14},
		bpf.LoadIndirect{Off: 27, Size: 1},
		bpf.JumpIf{Cond: bpf.JumpBitsSet, Val: 2, SkipFalse: 1},
		bpf.RetConstant{Val: 30},
		bpf.RetConstant{},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.ETH_P_IPV6, SkipFalse: 7},
		bpf.LoadAbsolute{Off: 20, Size: 1},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_ICMPV6, SkipFalse: 1},
		bpf.RetConstant{Val: 38},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_TCP, SkipFalse: 3},
		bpf.LoadAbsolute{Off: 67, Size: 1},
		bpf.JumpIf{Cond: bpf.JumpBitsSet, Val: 2, SkipFalse: 1},
		bpf.RetConstant{Val: 38},
		bpf.RetConstant{},
	}
}

func guestFrameAddress(frame []byte) netip.Addr {
	var address netip.Addr
	if len(frame) < 14 {
		return address
	}
	switch binary.BigEndian.Uint16(frame[12:14]) {
	case unix.ETH_P_ARP:
		if len(frame) >= 32 && binary.BigEndian.Uint16(frame[14:16]) == 1 &&
			binary.BigEndian.Uint16(frame[16:18]) == unix.ETH_P_IP && frame[18] == 6 && frame[19] == 4 &&
			slices.Equal(frame[6:12], frame[22:28]) {
			address = netip.AddrFrom4([4]byte(frame[28:32]))
		}
	case unix.ETH_P_IP:
		if len(frame) >= 30 && frame[14]>>4 == 4 && frame[14]&15 >= 5 {
			address = netip.AddrFrom4([4]byte(frame[26:30]))
		}
	case unix.ETH_P_IPV6:
		if len(frame) >= 38 && frame[14]>>4 == 6 {
			address = netip.AddrFrom16([16]byte(frame[22:38]))
		}
	}
	if !usableGuestIP(address) {
		return netip.Addr{}
	}
	return address
}

func (monitor *GuestAddressMonitor) readPort(ctx context.Context, index int, port *guestAddressPort, capture *os.File) {
	stop := context.AfterFunc(ctx, func() { _ = capture.Close() })
	defer func() {
		stop()
		_ = capture.Close()
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		if monitor.ports[index] == port {
			delete(monitor.ports, index)
		}
	}()
	var header [38]byte
	for ctx.Err() == nil {
		n, err := capture.Read(header[:])
		if err != nil {
			return
		}
		address := guestFrameAddress(header[:n])
		if address.IsValid() {
			monitor.mu.Lock()
			if len(port.addresses) == maxObservedGuestIPs && port.addresses[address].IsZero() {
				var oldest netip.Addr
				for value, at := range port.addresses {
					if !oldest.IsValid() || at.Before(port.addresses[oldest]) {
						oldest = value
					}
				}
				delete(port.addresses, oldest)
			}
			port.addresses[address] = time.Now()
			monitor.mu.Unlock()
		}
	}
}

func (monitor *GuestAddressMonitor) refreshLAN(ctx context.Context) {
	query, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	vlan, neighbors := sharedLANGuestNeighbors(query)
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	monitor.lanVLAN, monitor.lanIPs = vlan, neighbors
}

func sharedLANGuestNeighbors(ctx context.Context) (uint16, map[string][]netip.Addr) {
	// Hosts without shared LAN normally have no management port. Avoid
	// asking OVS for a missing port on every neighbor refresh.
	if _, err := os.Stat(filepath.Join("/sys/class/net", sharedManagementInterface)); os.IsNotExist(err) {
		return 0, nil
	}
	bridge, err := ovs(ctx, "port-to-br", sharedManagementInterface)
	if err != nil || bridge != Switch {
		return 0, nil
	}
	tag, err := ovs(ctx, "get", "Port", sharedManagementInterface, "tag")
	vlan, parseErr := strconv.ParseUint(tag, 10, 16)
	if err != nil || parseErr != nil || vlan < 2 || vlan > MaxVLAN {
		return 0, nil
	}
	raw, err := run(ctx, "/usr/sbin/ip", "-j", "neighbor", "show", "dev", sharedManagementInterface)
	if err != nil {
		return 0, nil
	}
	neighbors := parseGuestNeighbors(raw)
	current, err := ovs(ctx, "get", "Port", sharedManagementInterface, "tag")
	if err != nil || current != tag {
		return 0, nil
	}
	return uint16(vlan), neighbors
}

func parseGuestNeighbors(raw string) map[string][]netip.Addr {
	var rows []struct {
		Target string   `json:"dst"`
		MAC    string   `json:"lladdr"`
		State  []string `json:"state"`
	}
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	result := make(map[string][]netip.Addr)
	for _, row := range rows {
		address, addressErr := netip.ParseAddr(row.Target)
		mac, macErr := net.ParseMAC(row.MAC)
		if addressErr != nil || macErr != nil || len(mac) != 6 || !usableGuestIP(address) ||
			!slices.ContainsFunc(row.State, func(value string) bool {
				return value == "REACHABLE" || value == "STALE" || value == "DELAY" || value == "PROBE"
			}) {
			continue
		}
		key := mac.String()
		if len(result[key]) < maxObservedGuestIPs {
			result[key] = append(result[key], address)
		}
	}
	return result
}
