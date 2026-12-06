package agent

import (
	"context"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"virtualization-platform/host-os"
	"virtualization-platform/update-engine"
)

type UpdateServiceHealth struct {
	Unit  string `json:"unit"`
	State string `json:"state"`
}

type UpdateHostHealth struct {
	AgentID         string                `json:"agentId"`
	BootID          string                `json:"bootId"`
	Kernel          string                `json:"kernel"`
	KernelBootFiles bool                  `json:"kernelBootFiles"`
	NetworkLinks    []string              `json:"networkLinks"`
	Services        []UpdateServiceHealth `json:"services"`
}

var kernelRelease = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$`)
var updateServiceUnit = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9@._-]{0,110}\.service$`)

func (health UpdateHostHealth) valid(agentID string) bool {
	if health.AgentID != agentID || !ValidID(health.BootID) || !kernelRelease.MatchString(health.Kernel) ||
		len(health.Services) == 0 || len(health.Services) > 12 || len(health.NetworkLinks) > 256 {
		return false
	}
	seen := map[string]bool{}
	for _, entry := range health.Services {
		if !updateServiceUnit.MatchString(entry.Unit) || seen[entry.Unit] ||
			!slices.Contains([]string{"active", "inactive", "failed", "activating", "deactivating", "reloading", "unknown"}, entry.State) {
			return false
		}
		seen[entry.Unit] = true
	}
	for _, name := range health.NetworkLinks {
		if name == "" || len(name) > 64 {
			return false
		}
	}
	return true
}

func (l Linux) UpdateHealth(ctx context.Context, agentID string) (UpdateHostHealth, error) {
	if runtime.GOOS != "linux" || agentID != l.AgentID {
		return UpdateHostHealth{}, ErrProtocol
	}
	boot := update.HostRestartBootID()
	kernelFile, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return UpdateHostHealth{}, err
	}
	kernel := strings.TrimSpace(string(kernelFile))
	if !ValidID(boot) || !kernelRelease.MatchString(kernel) {
		return UpdateHostHealth{}, ErrProtocol
	}
	links, err := updateNetworkLinks()
	if err != nil {
		return UpdateHostHealth{}, err
	}
	role := hostos.InstallationRole()
	units := updateRoleUnits(role)
	if _, err := os.Stat("/etc/bbhyper/quorum/member.json"); err == nil && role != hostos.RoleQuorum {
		units = append(units, "bbh-quorum.service")
	}
	result := UpdateHostHealth{
		AgentID:         l.AgentID,
		BootID:          boot,
		Kernel:          kernel,
		KernelBootFiles: kernelBootFilesReady(os.DirFS("/boot"), kernel),
		NetworkLinks:    links,
		Services:        make([]UpdateServiceHealth, len(units)),
	}
	for index, unit := range units {
		query, cancel := context.WithTimeout(ctx, 2*time.Second)
		output, _ := exec.CommandContext(query, "/usr/bin/systemctl", "show", "--property=ActiveState", "--value", "--", unit).Output()
		cancel()
		result.Services[index] = UpdateServiceHealth{Unit: unit, State: updateServiceState(string(output))}
	}
	return result, nil
}

// The agent's ProtectKernelModules sandbox hides the module tree. Check the
// boot artifacts corresponding to the kernel observed through procfs.
func kernelBootFilesReady(boot fs.FS, kernel string) bool {
	for _, prefix := range []string{"vmlinuz-", "initrd.img-"} {
		info, err := fs.Stat(boot, prefix+kernel)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	return true
}

func updateRoleUnits(role string) []string {
	required := []string{"bbh-agent.service", "bbh-init.service"}
	switch role {
	case hostos.RoleAllInOne:
		return append(required, "postgresql@17-main.service", "bbh-manager.service", "bbh-web.service")
	case hostos.RoleCompute:
		return required
	case hostos.RoleQuorum:
		return append(required, "bbh-quorum.service")
	case hostos.RoleBackup:
		return append(required, "bbh-backup-node.service")
	default:
		return []string{"bbh-remote-agent.service"}
	}
}

func updateServiceState(output string) string {
	state := strings.TrimSpace(output)
	switch state {
	case "active", "inactive", "failed", "activating", "deactivating", "reloading":
		return state
	default:
		return "unknown"
	}
}

func updateNetworkLinks() ([]string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0)
	for _, nic := range interfaces {
		if nic.Flags&(net.FlagUp|net.FlagLoopback) != net.FlagUp {
			continue
		}
		addresses, err := nic.Addrs()
		if err != nil {
			return nil, err
		}
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err == nil && prefix.Addr().IsGlobalUnicast() {
				names = append(names, nic.Name)
				break
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

func updateHealthHandler(agentID string, probe func(context.Context, string) (UpdateHostHealth, error)) http.HandlerFunc {
	slots := make(chan struct{}, 2)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"update_health_access_denied"})
			return
		}
		if r.PathValue("id") != agentID {
			writeVM(w, http.StatusNotFound, VMError{"host_identity"})
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		result, err := probe(ctx, agentID)
		if err != nil || !result.valid(agentID) {
			writeVM(w, http.StatusServiceUnavailable, VMError{"update_health_unavailable"})
			return
		}
		writeVM(w, http.StatusOK, result)
	}
}

func (c *Client) UpdateHealth(ctx context.Context, agentID string) (UpdateHostHealth, error) {
	var result UpdateHostHealth
	if !ValidID(agentID) {
		return result, ErrProtocol
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/v1/update-health/"+agentID, nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if err := requestJSON(c.client, req, &result, 32<<10); err != nil {
		return UpdateHostHealth{}, err
	}
	if !result.valid(agentID) {
		return UpdateHostHealth{}, ErrProtocol
	}
	return result, nil
}
