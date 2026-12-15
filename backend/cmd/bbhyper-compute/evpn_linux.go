package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"virtualization-platform/network-engine"
)

func manageEVPN(ctx context.Context, args []string) error {
	usage := errors.New("usage: network evpn config|up|down --local IP --peer IP --asn ASN --vni VNI")
	if len(args) == 0 {
		return usage
	}
	f := flag.NewFlagSet("network evpn", flag.ContinueOnError)
	vni := f.Uint("vni", 0, "Layer 2 VNI")
	local := f.String("local", "", "Local VTEP IPv4")
	peer := f.String("peer", "", "Remote VTEP IPv4")
	asn := f.Uint("asn", 0, "Private 16-bit ASN")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || *vni > network.MaxVNI || *asn > 65534 {
		return usage
	}
	l, err := netip.ParseAddr(*local)
	if err != nil {
		return usage
	}
	p, err := netip.ParseAddr(*peer)
	if err != nil {
		return usage
	}
	g := network.EVPNGateway{VXLAN: network.VXLAN{VNI: uint32(*vni), Local: l, Peer: p}, ASN: uint32(*asn)}
	switch args[0] {
	case "config":
		config, err := g.Config()
		if err != nil {
			return err
		}
		_, err = fmt.Print(config)
		return err
	case "up":
		if err := g.Start(ctx); err != nil {
			return err
		}
		fmt.Println(g.Bridge())
		return nil
	case "down":
		return g.Stop(ctx)
	}
	return usage
}
