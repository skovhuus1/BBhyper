package nodepreflight

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

//go:embed inventory.sh
var inventoryScript string

type OS struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Name    string `json:"name"`
	Kernel  string `json:"kernel"`
}

type CPU struct {
	Architecture   string `json:"architecture"`
	Model          string `json:"model"`
	Logical        int    `json:"logical"`
	Virtualization string `json:"virtualization,omitempty"`
	KVMDevice      bool   `json:"kvmDevice"`
}

type Disk struct {
	Name           string   `json:"name"`
	Type           string   `json:"type"`
	Bytes          uint64   `json:"size"`
	Filesystem     string   `json:"fstype,omitempty"`
	PartitionTable string   `json:"pttype,omitempty"`
	Model          string   `json:"model,omitempty"`
	ReadOnly       bool     `json:"ro"`
	Removable      bool     `json:"rm"`
	Mountpoints    []string `json:"mountpoints,omitempty"`
	Children       []Disk   `json:"children,omitempty"`
}

type Interface struct {
	Name      string   `json:"name"`
	State     string   `json:"state"`
	Addresses []string `json:"addresses"`
}

type Proposal struct {
	Name              string   `json:"name"`
	Roles             []string `json:"roles"`
	Management        string   `json:"managementInterface,omitempty"`
	StorageCandidates []string `json:"storageCandidates,omitempty"`
}

type Report struct {
	HostKey
	InspectedAt   time.Time   `json:"inspectedAt"`
	Hostname      string      `json:"hostname"`
	OS            OS          `json:"os"`
	CPU           CPU         `json:"cpu"`
	MemoryBytes   uint64      `json:"memoryBytes"`
	RootFreeBytes uint64      `json:"rootFreeBytes"`
	VarFreeBytes  uint64      `json:"varFreeBytes"`
	Disks         []Disk      `json:"disks"`
	Interfaces    []Interface `json:"interfaces"`
	Services      []string    `json:"services"`
	Processes     []string    `json:"virtualizationProcesses"`
	VMs           int         `json:"configuredVms"`
	Containers    int         `json:"configuredContainers"`
	Status        string      `json:"status"`
	Findings      []string    `json:"findings"`
	Missing       []string    `json:"missing,omitempty"`
	Proposal      Proposal    `json:"proposal"`
}

var sections = []string{"uid", "hostname", "kernel", "os", "cpu", "memory", "disks", "interfaces",
	"routes4", "routes6", "ssh_connection", "space", "services", "processes", "guests", "flags"}

func runInventory(client *ssh.Client) ([]byte, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, ErrInspection
	}
	defer session.Close()
	output := boundedOutput{}
	session.Stdin = strings.NewReader(inventoryScript)
	session.Stdout = &output
	if err := session.Run("/bin/sh -s"); err != nil {
		return nil, ErrInspection
	}
	return output.buffer.Bytes(), nil
}

type boundedOutput struct{ buffer bytes.Buffer }

func (output *boundedOutput) Write(data []byte) (int, error) {
	const maxOutput = 512 * 1024
	if len(data) > maxOutput-output.buffer.Len() {
		return 0, errors.New("node inventory exceeded output limit")
	}
	return output.buffer.Write(data)
}

func decodeInventory(output []byte) (map[string]string, error) {
	read := make(map[string]string, len(sections))
	seen := make(map[string]bool, len(sections))
	for line := range strings.SplitSeq(strings.TrimSpace(string(output)), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || !slices.Contains(sections, key) || seen[key] {
			return nil, ErrInspection
		}
		seen[key] = true
		if value == "-" {
			continue
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(value)
		if err != nil {
			return nil, ErrInspection
		}
		read[key] = string(decoded)
	}
	return read, nil
}

func parseInventory(key HostKey, output []byte) (Report, error) {
	values, err := decodeInventory(output)
	if err != nil {
		return Report{}, err
	}
	uid, err := strconv.ParseUint(strings.TrimSpace(values["uid"]), 10, 32)
	if err != nil {
		return Report{}, ErrInspection
	}
	if uid != 0 {
		return Report{}, ErrRoot
	}
	report := Report{HostKey: key, InspectedAt: time.Now().UTC(), Hostname: label(values["hostname"]),
		Disks: []Disk{}, Interfaces: []Interface{}, Findings: []string{},
		Services: []string{}, Processes: []string{}, Proposal: Proposal{Roles: []string{}}}
	for _, field := range sections[1:] {
		if _, ok := values[field]; !ok {
			report.Missing = append(report.Missing, field)
		}
	}
	release := parseOSRelease(values["os"])
	report.OS = OS{ID: release["ID"], Version: release["VERSION_ID"], Name: release["PRETTY_NAME"]}
	kernel := strings.Fields(values["kernel"])
	var system string
	if len(kernel) == 3 {
		system, report.OS.Kernel, report.CPU.Architecture = label(kernel[0]), label(kernel[1]), label(kernel[2])
	}
	parseCPU(values["cpu"], &report.CPU)
	flags := strings.Fields(values["flags"])
	report.CPU.KVMDevice = slices.Contains(flags, "kvm_device")
	if amount, err := strconv.ParseUint(strings.TrimSpace(values["memory"]), 10, 54); err == nil {
		report.MemoryBytes = amount * 1024
	}
	var disks struct {
		Devices []Disk `json:"blockdevices"`
	}
	if json.Unmarshal([]byte(values["disks"]), &disks) == nil && len(disks.Devices) > 0 {
		report.Disks = disks.Devices
	} else if !slices.Contains(report.Missing, "disks") {
		report.Missing = append(report.Missing, "disks")
	}
	if entries, err := parseInterfaces(values["interfaces"]); err == nil {
		report.Interfaces = entries
	} else if !slices.Contains(report.Missing, "interfaces") {
		report.Missing = append(report.Missing, "interfaces")
	}
	free := diskSpace(values["space"])
	if len(free) == 2 {
		report.RootFreeBytes, report.VarFreeBytes = free[0], free[1]
	}
	for line := range strings.SplitSeq(values["services"], "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.HasSuffix(fields[0], ".service") {
			report.Services = append(report.Services, label(fields[0]))
		}
	}
	for line := range strings.SplitSeq(values["processes"], "\n") {
		name := label(line)
		if virtualizationProcess(name) && !slices.Contains(report.Processes, name) {
			report.Processes = append(report.Processes, name)
		}
	}
	for _, kind := range strings.Fields(values["guests"]) {
		switch kind {
		case "vm":
			report.VMs++
		case "container":
			report.Containers++
		}
	}
	management := connectedInterface(values["ssh_connection"], report.Interfaces)
	if management == "" {
		management = routeInterface(values["routes4"], values["routes6"])
	}
	report.assess(system, flags, free, management)
	return report, nil
}

func label(value string) string {
	value = strings.TrimSpace(value)
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}

func parseOSRelease(value string) map[string]string {
	fields := make(map[string]string, 3)
	for line := range strings.SplitSeq(value, "\n") {
		key, raw, ok := strings.Cut(line, "=")
		if !ok || (key != "ID" && key != "VERSION_ID" && key != "PRETTY_NAME") {
			continue
		}
		raw = strings.TrimSpace(raw)
		if parsed, err := strconv.Unquote(raw); err == nil {
			raw = parsed
		}
		fields[key] = label(strings.Trim(raw, "'\""))
	}
	return fields
}

func parseCPU(value string, cpu *CPU) {
	var data struct {
		Fields []struct {
			Field string `json:"field"`
			Value string `json:"data"`
		} `json:"lscpu"`
	}
	if json.Unmarshal([]byte(value), &data) != nil {
		return
	}
	for _, pair := range data.Fields {
		switch strings.TrimSuffix(pair.Field, ":") {
		case "CPU(s)":
			cpu.Logical, _ = strconv.Atoi(strings.TrimSpace(pair.Value))
		case "Model name":
			cpu.Model = label(pair.Value)
		case "Virtualization":
			cpu.Virtualization = label(pair.Value)
		}
	}
}

func parseInterfaces(value string) ([]Interface, error) {
	var raw []struct {
		Name  string   `json:"ifname"`
		State string   `json:"operstate"`
		Flags []string `json:"flags"`
		Info  []struct {
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal([]byte(value), &raw); err != nil {
		return nil, err
	}
	interfaces := make([]Interface, 0, len(raw))
	for _, item := range raw {
		if slices.Contains(item.Flags, "LOOPBACK") {
			continue
		}
		entry := Interface{Name: label(item.Name), State: label(item.State), Addresses: []string{}}
		for _, address := range item.Info {
			prefix, err := netip.ParsePrefix(address.Local + "/" + strconv.Itoa(address.Prefix))
			if err == nil {
				entry.Addresses = append(entry.Addresses, prefix.String())
			}
		}
		interfaces = append(interfaces, entry)
	}
	return interfaces, nil
}

func diskSpace(value string) []uint64 {
	var free []uint64
	for line := range strings.SplitSeq(value, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 6 {
			if amount, err := strconv.ParseUint(fields[3], 10, 64); err == nil {
				free = append(free, amount)
			}
		}
	}
	return free
}

func connectedInterface(connection string, interfaces []Interface) string {
	fields := strings.Fields(connection)
	if len(fields) != 4 {
		return ""
	}
	local, err := netip.ParseAddr(fields[2])
	if err != nil {
		return ""
	}
	for _, entry := range interfaces {
		for _, value := range entry.Addresses {
			prefix, err := netip.ParsePrefix(value)
			if err == nil && prefix.Addr().Unmap() == local.Unmap() {
				return entry.Name
			}
		}
	}
	return ""
}

func routeInterface(values ...string) string {
	for _, value := range values {
		var routes []struct {
			Device string `json:"dev"`
			Metric int    `json:"metric"`
		}
		if json.Unmarshal([]byte(value), &routes) != nil {
			continue
		}
		var device string
		var metric int
		for _, route := range routes {
			if route.Device != "" && (device == "" || route.Metric < metric) {
				device, metric = label(route.Device), route.Metric
			}
		}
		if device != "" {
			return device
		}
	}
	return ""
}

func virtualizationProcess(name string) bool {
	for _, prefix := range []string{"qemu-system", "qemu-kvm", "lxc-start", "xenstored", "vmware-vmx", "firecracker", "containerd-shim"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func (report *Report) assess(system string, flags []string, free []uint64, device string) {
	report.Status = "compatible"
	if report.OS.ID != "debian" || report.OS.Version != "13" || system != "Linux" || report.CPU.Architecture != "x86_64" {
		report.Findings = append(report.Findings, "unsupported_system")
	}
	if !slices.Contains(flags, "systemd") {
		report.Findings = append(report.Findings, "systemd_missing")
	}
	if len(report.Missing) != 0 || report.Hostname == "" || report.MemoryBytes == 0 || report.CPU.Logical <= 0 || len(free) != 2 {
		report.Findings = append(report.Findings, "incomplete_inventory")
	}
	if len(free) == 2 && (free[0] == 0 || free[1] == 0) {
		report.Findings = append(report.Findings, "storage_full")
	}
	if len(report.Findings) != 0 {
		report.Status = "unsupported"
	}
	for _, flag := range []string{"bbhyper", "proxmox", "xcp", "vmware"} {
		if slices.Contains(flags, flag) {
			report.risk("existing_" + flag)
		}
	}
	if report.VMs > 0 || report.Containers > 0 || len(report.Processes) > 0 {
		report.risk("existing_guests")
	}
	for _, service := range report.Services {
		if protectedService(service) {
			report.risk("active_workloads")
			break
		}
	}
	if hasDataDisks(report.Disks) {
		report.risk("existing_data_mounts")
	}
	if !report.CPU.KVMDevice {
		report.Findings = append(report.Findings, "kvm_unavailable")
	}
	if report.Status != "unsupported" {
		report.Proposal.Name = report.Hostname
		for _, disk := range report.Disks {
			if disk.Type == "disk" && !disk.ReadOnly && !disk.Removable && disk.Bytes > 0 && disk.Filesystem == "" &&
				disk.PartitionTable == "" && len(disk.Children) == 0 && !slices.ContainsFunc(disk.Mountpoints, func(point string) bool { return point != "" }) {
				report.Proposal.StorageCandidates = append(report.Proposal.StorageCandidates, disk.Name)
			}
		}
		if len(report.Proposal.StorageCandidates) > 0 {
			report.Proposal.Roles = append(report.Proposal.Roles, "storage")
		} else {
			report.Findings = append(report.Findings, "storage_candidate_missing")
		}
		if report.CPU.KVMDevice {
			report.Proposal.Roles = append(report.Proposal.Roles, "compute")
		}
		if len(report.Proposal.Roles) == 0 && report.Status == "compatible" {
			report.Status = "review_required"
		}
		for _, entry := range report.Interfaces {
			if entry.Name == device {
				report.Proposal.Management = device
				break
			}
		}
	}
}

func protectedService(value string) bool {
	for _, name := range []string{"libvirtd", "virtqemud", "docker", "containerd", "podman", "kubelet", "pvedaemon",
		"xapi", "nginx", "apache2", "postgresql", "mariadb", "mysql", "ceph", "smbd", "nfs-server"} {
		if value == name+".service" || strings.HasPrefix(value, name+"@") || strings.HasPrefix(value, name+"-") {
			return true
		}
	}
	return false
}

func hasDataDisks(disks []Disk) bool {
	for _, disk := range disks {
		mounted := false
		for _, point := range disk.Mountpoints {
			if point == "" {
				continue
			}
			mounted = true
			if !slices.Contains([]string{"/", "/boot", "/boot/efi", "/var", "[SWAP]"}, point) {
				return true
			}
		}
		if !mounted && !disk.ReadOnly && !disk.Removable && len(disk.Children) == 0 &&
			(disk.PartitionTable != "" || (disk.Filesystem != "" && disk.Filesystem != "swap")) {
			return true
		}
		if hasDataDisks(disk.Children) {
			return true
		}
	}
	return false
}

func (report *Report) risk(finding string) {
	if report.Status == "compatible" {
		report.Status = "review_required"
	}
	report.Findings = append(report.Findings, finding)
}
