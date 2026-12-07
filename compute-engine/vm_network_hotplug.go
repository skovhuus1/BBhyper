package compute

import (
	"fmt"
	"strconv"

	"virtualization-platform/network-engine"
)

func qemuAdapterNetdev(slot uint8) string {
	if slot == 0 {
		return "guestnet"
	}
	return "guestnet" + strconv.Itoa(int(slot))
}

func qemuNetworkRootPort(slot uint8) string { return "bbh-nic-port-" + strconv.Itoa(int(slot)) }

func qemuHotplugNIC(slot uint8) string { return "bbh-nic-" + strconv.Itoa(int(slot)) }

func addNetworkRootPorts(args []string) []string {
	// Two multifunction devices leave the rest of the Q35 root bus free for
	// the fixed VM hardware and keep each network slot's address stable.
	for slot := uint8(0); slot <= network.MaxAdditionalNetworkAdapterSlot; slot++ {
		root := fmt.Sprintf("pcie-root-port,id=%s,bus=pcie.0,addr=0x%x.%d,chassis=%d,slot=%d",
			qemuNetworkRootPort(slot), 0x1a+slot/8, slot%8, slot+1, slot+1)
		if slot%8 == 0 {
			root += ",multifunction=on"
		}
		args = append(args, "-device", root)
	}
	return args
}
