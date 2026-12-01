package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/netip"
	"os"

	"virtualization-platform/network-engine"
)

func manageVXLAN(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute network vxlan preview|apply|status [arguments]")
	}
	switch args[0] {
	case "status":
		flags := flag.NewFlagSet("network vxlan status", flag.ContinueOnError)
		vlan := flags.Uint("vlan", 0, "Local port group VLAN")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *vlan < 2 || *vlan > network.MaxVLAN {
			return errors.New("provide a configurable VLAN")
		}
		status, err := network.InspectVXLAN(ctx, uint16(*vlan))
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(status)
	case "preview":
		flags := flag.NewFlagSet("network vxlan preview", flag.ContinueOnError)
		vlan := flags.Uint("vlan", 0, "Local port group VLAN")
		vni := flags.Uint("vni", 0, "Shared VXLAN Network Identifier")
		local := flags.String("local", "", "Local underlay IP address")
		peer := flags.String("peer", "", "Remote underlay IP address")
		remove := flags.Bool("remove", false, "Preview removing the local tunnel")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *vlan < 2 || *vlan > network.MaxVLAN || *vni > network.MaxVNI {
			return errors.New("provide a configurable VLAN and valid VXLAN endpoint settings")
		}
		var desired *network.VXLAN
		if *remove {
			if *vni != 0 || *local != "" || *peer != "" {
				return errors.New("specify only the VLAN when previewing tunnel removal")
			}
		} else {
			source, sourceErr := netip.ParseAddr(*local)
			target, targetErr := netip.ParseAddr(*peer)
			if sourceErr != nil || targetErr != nil {
				return errors.New("provide both unicast underlay IP addresses")
			}
			desired = &network.VXLAN{VNI: uint32(*vni), Local: source, Peer: target}
		}
		preview, err := network.PreviewVXLAN(ctx, uint16(*vlan), desired)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(preview)
	case "apply":
		flags := flag.NewFlagSet("network vxlan apply", flag.ContinueOnError)
		path := flags.String("plan", "", "VXLAN preview or rollback file (- for stdin)")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *path == "" {
			return errors.New("provide a VXLAN preview or rollback using --plan")
		}
		plan, err := loadVXLANPlan(*path)
		if err != nil {
			return err
		}
		rollback, err := network.ApplyVXLAN(ctx, plan)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(rollback)
	default:
		return errors.New("unknown VXLAN command")
	}
}

func loadVXLANPlan(path string) (network.VXLANPlan, error) {
	input := os.Stdin
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return network.VXLANPlan{}, err
		}
		defer file.Close()
		input = file
	}
	body, err := io.ReadAll(io.LimitReader(input, 4097))
	if err != nil {
		return network.VXLANPlan{}, err
	}
	if len(body) > 4096 {
		return network.VXLANPlan{}, errors.New("the VXLAN plan is too large")
	}
	var preview network.VXLANPreview
	if err := json.Unmarshal(body, &preview); err != nil {
		return network.VXLANPlan{}, err
	}
	return preview.VXLANPlan, nil
}
