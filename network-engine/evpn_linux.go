package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"strconv"
	"syscall"

	"time"
)

// EVPNGateway represents a dedicated L2 VTEP. The access port is connected
// separately, so a failed activation cannot move an existing host interface.
type EVPNGateway struct {
	VXLAN
	ASN uint32
}

func (g EVPNGateway) Config() (string, error) {
	if !g.Valid() || !g.Local.Is4() || g.ASN < 64512 || g.ASN > 65534 {
		return "", errors.New("EVPN requires distinct IPv4 VTEPs, a valid VNI and private ASN 64512–65534")
	}
	return fmt.Sprintf(`router bgp %d
 bgp router-id %s
 no bgp default ipv4-unicast
 neighbor %s remote-as %d
 neighbor %s update-source %s
 address-family l2vpn evpn
  neighbor %s activate
  advertise-all-vni
 exit-address-family
exit
`, g.ASN, g.Local, g.Peer, g.ASN, g.Peer, g.Local, g.Peer), nil
}

func (g EVPNGateway) Bridge() string { return "bbebr" + strconv.Itoa(int(g.VNI)) }
func (g EVPNGateway) tunnel() string { return "bbevx" + strconv.Itoa(int(g.VNI)) }
func (g EVPNGateway) owner() string {
	return fmt.Sprintf("bbhyper-evpn:%d:%s:%s:%d", g.VNI, g.Local, g.Peer, g.ASN)
}

func (g EVPNGateway) Start(ctx context.Context) (err error) {
	if _, err = g.Config(); err != nil {
		return err
	}
	if _, err = vxlanRoute(ctx, g.VXLAN); err != nil {
		return err
	}
	br, vx := g.Bridge(), g.tunnel()
	ip := func(args ...string) error { _, e := run(ctx, "/usr/sbin/ip", args...); return e }
	if err = ip("link", "add", br, "type", "bridge", "stp_state", "0", "mcast_snooping", "0"); err != nil {
		return err
	}
	created := []string{br}
	defer func() {
		if err == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		for i := len(created) - 1; i >= 0; i-- {
			_, e := run(cleanup, "/usr/sbin/ip", "link", "del", created[i])
			err = errors.Join(err, e)
		}
	}()
	if err = ip("link", "add", vx, "type", "vxlan", "id", strconv.Itoa(int(g.VNI)), "local", g.Local.String(), "dstport", "4789", "nolearning"); err != nil {
		return err
	}
	created = append(created, vx)
	for _, link := range created {
		if err = ip("link", "set", "dev", link, "alias", g.owner()); err != nil {
			return err
		}
	}
	if err = ip("link", "set", vx, "master", br); err != nil {
		return err
	}
	if err = ip("link", "set", "dev", vx, "type", "bridge_slave", "learning", "off"); err != nil {
		return err
	}
	if err = ip("link", "set", br, "up"); err != nil {
		return err
	}
	return ip("link", "set", vx, "up")
}

func (g EVPNGateway) Stop(ctx context.Context) error {
	if _, err := g.Config(); err != nil {
		return err
	}
	br, vx := g.Bridge(), g.tunnel()
	// iproute2 detail output is not valid JSON on all supported kernels.
	links, err := evpnLinks()
	if err != nil {
		return err
	}
	var tunnel bool
	owner, found := links[br]
	if !found || owner.alias != g.owner() || owner.kind != "bridge" || owner.master != 0 {
		return errors.New("EVPN bridge ownership mismatch")
	}

	for name, link := range links {
		if link.master == owner.index && name != vx {
			return errors.New("detach access ports from the EVPN bridge first")
		}
		if name == vx {
			if link.alias != g.owner() || link.kind != "vxlan" || link.master != owner.index {
				return errors.New("EVPN tunnel ownership mismatch")
			}
			tunnel = true
		}
	}

	if tunnel {
		if _, err := run(ctx, "/usr/sbin/ip", "link", "del", vx); err != nil {
			return err
		}
	}
	_, err = run(ctx, "/usr/sbin/ip", "link", "del", br)
	return err
}

type evpnLink struct {
	index, master uint32
	alias, kind   string
}

func evpnLinks() (map[string]evpnLink, error) {
	data, err := syscall.NetlinkRIB(unix.RTM_GETLINK, unix.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	messages, err := syscall.ParseNetlinkMessage(data)
	if err != nil {
		return nil, err
	}
	links := map[string]evpnLink{}
	for _, msg := range messages {
		if msg.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
			return nil, errors.New("interrupted EVPN link dump")
		}
		if msg.Header.Type != unix.RTM_NEWLINK {
			continue
		}
		if len(msg.Data) < unix.SizeofIfInfomsg {
			return nil, errors.New("short link record")
		}
		link := evpnLink{index: binary.NativeEndian.Uint32(msg.Data[4:8])}
		attrs, err := syscall.ParseNetlinkRouteAttr(&msg)
		if err != nil {
			return nil, err
		}
		name := ""
		for _, attr := range attrs {
			switch attr.Attr.Type & 0x3fff {
			case unix.IFLA_IFNAME:
				name = string(bytes.TrimRight(attr.Value, "\x00"))
			case unix.IFLA_IFALIAS:
				link.alias = string(bytes.TrimRight(attr.Value, "\x00"))
			case unix.IFLA_MASTER:
				if len(attr.Value) != 4 {
					return nil, errors.New("invalid master index")
				}
				link.master = binary.NativeEndian.Uint32(attr.Value)
			case unix.IFLA_LINKINFO:
				for nested := attr.Value; len(nested) >= 4; {
					size := int(binary.NativeEndian.Uint16(nested))
					aligned := (size + 3) &^ 3
					if size < 4 || aligned > len(nested) {
						return nil, errors.New("invalid link attributes")
					}
					if binary.NativeEndian.Uint16(nested[2:4])&0x3fff == unix.IFLA_INFO_KIND {
						link.kind = string(bytes.TrimRight(nested[4:size], "\x00"))
					}
					nested = nested[aligned:]
				}
			}
		}
		if name == "" || link.index == 0 {
			return nil, errors.New("missing link identity")
		}
		links[name] = link
	}
	return links, nil
}
