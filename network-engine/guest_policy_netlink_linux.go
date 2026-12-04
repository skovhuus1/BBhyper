package network

import (
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// These netfilter hook attributes come from linux/netfilter/nf_tables.h.
const (
	nftHookNumber  = 1
	nftHookDevice  = 3
	nftHookDevices = 4
	nftDeviceName  = 1
	nlaTypeMask    = 0x3fff
)

// Some nft builds omit netdev device names in JSON. Ask the kernel for the
// exact named chain and verify the binding directly in that case.
func verifyNetdevChainDevice(ctx context.Context, table, chain, name string, hook uint32) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_NETFILTER)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	deadline, ok := ctx.Deadline()
	remaining := time.Second
	if ok {
		remaining = time.Until(deadline)
	}
	if remaining <= 0 {
		return context.DeadlineExceeded
	}
	timeout := unix.NsecToTimeval(int64(remaining))
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeout); err != nil {
		return err
	}
	request := make([]byte, unix.NLMSG_HDRLEN, 128)
	request = append(request, unix.NFPROTO_NETDEV, 0, 0, 0)
	for _, attribute := range []struct {
		kind uint16
		name string
	}{{unix.NFTA_CHAIN_TABLE, table}, {unix.NFTA_CHAIN_NAME, chain}} {
		length := len(attribute.name) + 5
		request = binary.NativeEndian.AppendUint16(request, uint16(length))
		request = binary.NativeEndian.AppendUint16(request, attribute.kind)
		request = append(request, attribute.name...)
		request = append(request, make([]byte, alignNetlink(length)-length+1)...)
	}
	binary.NativeEndian.PutUint32(request, uint32(len(request)))
	binary.NativeEndian.PutUint16(request[4:], unix.NFNL_SUBSYS_NFTABLES<<8|unix.NFT_MSG_GETCHAIN)
	binary.NativeEndian.PutUint16(request[6:], unix.NLM_F_REQUEST)
	binary.NativeEndian.PutUint32(request[8:], 1)
	if err := unix.Sendto(fd, request, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	reply := make([]byte, 4096)
	n, origin, err := unix.Recvfrom(fd, reply, 0)
	if err != nil {
		return err
	}
	sender, ok := origin.(*unix.SockaddrNetlink)
	if !ok || sender.Pid != 0 {
		return errors.New("unexpected source for the netdev chain reply")
	}
	messages, err := syscall.ParseNetlinkMessage(reply[:n])
	if err != nil {
		return err
	}
	for _, message := range messages {
		if message.Header.Seq != 1 {
			continue
		}
		if message.Header.Type == unix.NLMSG_ERROR && len(message.Data) >= 4 {
			if code := int32(binary.NativeEndian.Uint32(message.Data)); code < 0 {
				return unix.Errno(-code)
			}
		}
		if message.Header.Type == unix.NFNL_SUBSYS_NFTABLES<<8|unix.NFT_MSG_NEWCHAIN && len(message.Data) >= 4 &&
			message.Data[0] == unix.NFPROTO_NETDEV && netdevChainMatches(message.Data[4:], table, chain, name, hook) {
			return nil
		}
	}
	return errors.New("kernel did not confirm the netdev chain binding")
}

func netdevChainMatches(payload []byte, table, chain, name string, hook uint32) bool {
	fields, ok := netlinkAttributes(payload)
	if !ok || netlinkString(fields[unix.NFTA_CHAIN_TABLE]) != table || netlinkString(fields[unix.NFTA_CHAIN_NAME]) != chain {
		return false
	}
	hooks, ok := netlinkAttributes(fields[unix.NFTA_CHAIN_HOOK])
	number := hooks[nftHookNumber]
	if !ok || len(number) != 4 || binary.BigEndian.Uint32(number) != hook {
		return false
	}
	if names, nested := hooks[nftHookDevices]; nested {
		devices, valid := netlinkAttributes(names)
		return valid && len(devices) == 1 && netlinkString(devices[nftDeviceName]) == name
	}
	return netlinkString(hooks[nftHookDevice]) == name
}

func netlinkString(data []byte) string {
	return strings.TrimSuffix(string(data), "\x00")
}

func alignNetlink(length int) int { return (length + 3) &^ 3 }

func netlinkAttributes(data []byte) (map[uint16][]byte, bool) {
	result := make(map[uint16][]byte)
	for len(data) >= 4 {
		length := int(binary.NativeEndian.Uint16(data))
		padded := alignNetlink(length)
		if length < 4 || padded > len(data) {
			return nil, false
		}
		kind := binary.NativeEndian.Uint16(data[2:]) & nlaTypeMask
		if _, exists := result[kind]; exists {
			return nil, false
		}
		result[kind] = data[4:length]
		data = data[padded:]
	}
	return result, len(data) == 0
}
