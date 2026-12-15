package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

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
	// Use netlink via ip instead of sysfs, which can reflect another netns.
	out, err := run(ctx, "/usr/sbin/ip", "-j", "-d", "link", "show")
	if err != nil {
		return err
	}
	var links []struct {
		Name   string `json:"ifname"`
		Alias  string `json:"ifalias"`
		Master string `json:"master"`
		Info   struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
	}
	if err = json.Unmarshal([]byte(out), &links); err != nil {
		return err
	}
	var bridge, tunnel bool
	for _, link := range links {
		if link.Master == br && link.Name != vx {
			return errors.New("detach access ports from the EVPN bridge first")
		}
		if link.Name != br && link.Name != vx {
			continue
		}
		if link.Alias != g.owner() {
			return errors.New("EVPN link ownership mismatch")
		}
		if link.Name == br {
			if link.Info.Kind != "bridge" || link.Master != "" {
				return errors.New("unexpected bridge configuration")
			}
			bridge = true
		} else {
			if link.Info.Kind != "vxlan" || link.Master != br {
				return errors.New("unexpected tunnel configuration")
			}
			tunnel = true
		}
	}
	if !bridge {
		return errors.New("managed EVPN bridge not found")
	}
	if tunnel {
		if _, err := run(ctx, "/usr/sbin/ip", "link", "del", vx); err != nil {
			return err
		}
	}
	_, err = run(ctx, "/usr/sbin/ip", "link", "del", br)
	return err
}
