package network

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
)

const (
	sharedManagementInterface = "bbh-mgmt"
	sharedLANWindow           = 120
)

var (
	ErrSharedLANConfiguration     = errors.New("the management configuration cannot be moved to a shared LAN")
	ErrSharedLANNetworkService    = errors.New("the host's management network does not use ifupdown")
	ErrSharedLANManagementRoute   = errors.New("management needs a single IPv4 default route over a physical port")
	ErrSharedLANManagementAddress = errors.New("the configured management address or gateway differs from the active network")
	ErrSharedLANPortGroup         = errors.New("the selected port group is unavailable for shared LAN")
	ErrSharedLANPath              = errors.New("the management reply does not use the shared LAN")
)

// SharedLANPlan describes the host and port group a shared management change
// would use. The revision binds the live identity to the ifupdown configuration.
type SharedLANPlan struct {
	Device           UplinkDevice   `json:"device"`
	PortGroup        UplinkVLAN     `json:"portGroup"`
	ManagementDevice string         `json:"managementDevice"`
	Method           string         `json:"method"`
	Addresses        []netip.Prefix `json:"addresses"`
	Gateway          netip.Addr     `json:"gateway"`
	LinkUp           bool           `json:"linkUp"`
	Revision         string         `json:"revision"`
}

func (plan SharedLANPlan) Valid() bool {
	if !plan.Device.Valid() || plan.ManagementDevice != sharedManagementInterface ||
		plan.PortGroup.VLAN < 2 || plan.PortGroup.VLAN > MaxVLAN || !ValidRevision(plan.PortGroup.Generation) ||
		!ValidRevision(plan.Revision) || !plan.Gateway.Is4() || !plan.Gateway.IsGlobalUnicast() ||
		(plan.Method != "dhcp" && plan.Method != "static") || len(plan.Addresses) == 0 || len(plan.Addresses) > 64 {
		return false
	}
	hasIPv4 := false
	for _, address := range plan.Addresses {
		if !address.IsValid() || !address.Addr().IsGlobalUnicast() {
			return false
		}
		hasIPv4 = hasIPv4 || address.Addr().Is4()
	}
	return hasIPv4
}

// SharedLANState tells the caller whether an exact change is awaiting
// confirmation, persisted, or restored by the local watchdog.
type SharedLANState struct {
	Status           string         `json:"status"`
	ID               string         `json:"id,omitempty"`
	Plan             *SharedLANPlan `json:"plan,omitempty"`
	SecondsRemaining int            `json:"secondsRemaining,omitempty"`
}

func (state SharedLANState) Valid() bool {
	switch state.Status {
	case "idle":
		return state.ID == "" && state.Plan == nil && state.SecondsRemaining == 0
	case "applying", "pending":
		if state.SecondsRemaining < 0 || state.SecondsRemaining > sharedLANWindow {
			return false
		}
	case "confirmed", "rolled_back", "needs_review":
		if state.SecondsRemaining != 0 {
			return false
		}
	default:
		return false
	}
	return uplinkOperation.MatchString(state.ID) && state.Plan != nil && state.Plan.Valid()
}

type sharedLANProfile struct {
	path      string
	original  []byte
	candidate []byte
	method    string
	changed   bool
	address   string
	mask      string
	gateway   string
}

func sharedLANConfigError(reason string) error {
	return fmt.Errorf("%w: %s", ErrSharedLANConfiguration, reason)
}

func sharedLANProfileMatches(plan SharedLANPlan, profile sharedLANProfile) bool {
	if profile.method == "dhcp" {
		return profile.address == "" && profile.mask == "" && profile.gateway == ""
	}
	if profile.method != "static" || profile.gateway != plan.Gateway.String() {
		return false
	}
	address, err := netip.ParsePrefix(profile.address)
	if profile.mask != "" {
		mask, maskErr := netip.ParseAddr(profile.mask)
		if maskErr != nil || !mask.Is4() {
			return false
		}
		maskBytes := mask.As4()
		prefixLength, size := net.IPMask(maskBytes[:]).Size()
		if size != 32 {
			return false
		}
		if err == nil {
			if address.Bits() != prefixLength {
				return false
			}
		} else {
			ip, ipErr := netip.ParseAddr(profile.address)
			if ipErr != nil || !ip.Is4() {
				return false
			}
			address = netip.PrefixFrom(ip, prefixLength)
		}
	}
	return address.Addr().Is4() && slices.Contains(plan.Addresses, address)
}

func sharedLANProfileFor(data []byte, device string) (sharedLANProfile, error) {
	var profile sharedLANProfile
	var lines []string
	var family string
	var managementBlock, ipv6, addedStartup bool
	for line := range strings.SplitAfterSeq(string(data), "\n") {
		content, comment, _ := strings.Cut(line, "#")
		fields := strings.Fields(content)
		if len(fields) == 0 {
			lines = append(lines, line)
			continue
		}
		if strings.HasSuffix(strings.TrimSpace(content), "\\") {
			return sharedLANProfile{}, sharedLANConfigError("continued ifupdown declarations require local configuration")
		}
		switch fields[0] {
		case "mapping", "rename":
			return sharedLANProfile{}, sharedLANConfigError("interface mappings and renames require local configuration")
		case "source", "source-directory":
			managementBlock = false
		case "auto", "allow-auto", "allow-hotplug":
			managementBlock = false
			if slices.Contains(fields[1:], sharedManagementInterface) {
				return sharedLANProfile{}, sharedLANConfigError("the internal management interface is already configured")
			}
			if !slices.Contains(fields[1:], device) {
				break
			}
			profile.changed = true
			remaining := slices.DeleteFunc(fields[1:], func(name string) bool { return name == device })
			if len(remaining) != 0 {
				lines = append(lines, fields[0]+" "+strings.Join(remaining, " ")+sharedLANLineEnd(line, comment))
			} else if comment != "" {
				lines = append(lines, "#"+comment)
			}
			continue
		case "iface":
			managementBlock = false
			if len(fields) < 2 {
				return sharedLANProfile{}, sharedLANConfigError("an interface declaration is incomplete")
			}
			if fields[1] == sharedManagementInterface {
				return sharedLANProfile{}, sharedLANConfigError("the internal management interface is already configured")
			}
			if fields[1] != device {
				if strings.HasPrefix(fields[1], device+":") {
					return sharedLANProfile{}, sharedLANConfigError("management aliases require local configuration")
				}
				break
			}
			if len(fields) != 4 {
				return sharedLANProfile{}, sharedLANConfigError("the management interface declaration is incomplete")
			}
			switch fields[2] {
			case "inet":
				if profile.method != "" || (fields[3] != "dhcp" && fields[3] != "static") {
					return sharedLANProfile{}, sharedLANConfigError("management needs one DHCP or static IPv4 declaration")
				}
				profile.method = fields[3]
			case "inet6":
				if ipv6 || !slices.Contains([]string{"auto", "dhcp", "static", "manual"}, fields[3]) {
					return sharedLANProfile{}, sharedLANConfigError("the management IPv6 method is unsupported or declared more than once")
				}
				ipv6 = true
			default:
				return sharedLANProfile{}, sharedLANConfigError("the management address family is unsupported")
			}
			if !addedStartup {
				end := sharedLANLineEnd(line, "")
				if end == "" {
					end = "\n"
				}
				lines = append(lines, "auto "+sharedManagementInterface+end)
				addedStartup = true
			}
			managementBlock, profile.changed = true, true
			family = fields[2]
			line = "iface " + sharedManagementInterface + " " + fields[2] + " " + fields[3] + sharedLANLineEnd(line, comment)
		default:
			if strings.HasPrefix(fields[0], "allow-") {
				managementBlock = false
				if slices.Contains(fields[1:], device) || slices.Contains(fields[1:], sharedManagementInterface) {
					return sharedLANProfile{}, sharedLANConfigError("a custom management activation class is configured")
				}
				break
			}
			if managementBlock && !slices.Contains([]string{
				"address", "netmask", "network", "gateway", "broadcast", "metric", "mtu", "hwaddress",
				"dns-nameservers", "dns-search", "dns-domain", "hostname", "clientid", "leasetime",
				"accept_ra", "autoconf", "privext", "dad-attempts", "dad-interval",
			}, fields[0]) {
				return sharedLANProfile{}, sharedLANConfigError("unsupported management interface option: " + fields[0])
			}
			if managementBlock && family == "inet" {
				var setting *string
				switch fields[0] {
				case "address":
					setting = &profile.address
				case "netmask":
					setting = &profile.mask
				case "gateway":
					setting = &profile.gateway
				}
				if setting != nil {
					if len(fields) != 2 || *setting != "" {
						return sharedLANProfile{}, sharedLANConfigError("ambiguous management option: " + fields[0])
					}
					*setting = fields[1]
				}
			}
		}
		lines = append(lines, line)
	}
	profile.candidate = []byte(strings.Join(lines, ""))
	return profile, nil
}

func sharedLANLineEnd(line, comment string) string {
	if comment != "" {
		return " #" + comment
	}
	if strings.HasSuffix(line, "\r\n") {
		return "\r\n"
	}
	if strings.HasSuffix(line, "\n") {
		return "\n"
	}
	return ""
}
