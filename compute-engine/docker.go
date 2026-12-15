package compute

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Only fixed operations on a dedicated Docker VM are supported. Never forward
// arbitrary Docker flags, host paths, shell commands or socket mounts.
type DockerRequest struct {
	CPUPercent   uint32 `json:"cpuPercent,omitempty"`
	MemoryMiB    uint32 `json:"memoryMiB,omitempty"`
	Action       string `json:"action"`
	Restart      string `json:"restart,omitempty"`
	ExtraPorts   string `json:"extraPorts,omitempty"`
	ExtraVolumes string `json:"extraVolumes,omitempty"`
	Environment  string `json:"environment,omitempty"`
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty"`
	Image        string `json:"image,omitempty"`
	Port         uint16 `json:"port,omitempty"`
	Target       uint16 `json:"target,omitempty"`
	Volume       string `json:"volume,omitempty"`
	Mount        string `json:"mount,omitempty"`
}
type DockerContainer struct {
	ID     string
	Names  string
	Image  string
	State  string
	Status string
	Ports  string
}
type DockerLocalImage struct {
	ID         string
	Repository string
	Tag        string
	Size       string
}
type DockerResult struct {
	Images     []DockerLocalImage `json:"images,omitempty"`
	Containers []DockerContainer  `json:"containers,omitempty"`
	Output     string             `json:"output,omitempty"`
	Failed     bool               `json:"failed,omitempty"`
	Truncated  bool               `json:"truncated,omitempty"`
}

var envKey = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")
var dockerImageID = regexp.MustCompile("^sha256:[0-9a-f]{64}$")
var dockerID = regexp.MustCompile("^[0-9a-f]{64}$")
var dockerName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}$")
var dockerImage = regexp.MustCompile("^[a-z0-9][a-z0-9._/-]*(:[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127})?(@sha256:[0-9a-f]{64})?$")
var dockerMount = regexp.MustCompile("^(/[a-zA-Z0-9_][a-zA-Z0-9_.-]*)+$")

func (r DockerRequest) Valid() bool { return r.arguments() != nil }
func (r DockerRequest) arguments() []string {
	switch r.Action {
	case "create":
		if r.ID != "" || !dockerName.MatchString(r.Name) || len(r.Image) > 255 || !dockerImage.MatchString(r.Image) ||
			(r.Port == 0) != (r.Target == 0) || (r.Volume == "") != (r.Mount == "") {
			return nil
		}
		restart := r.Restart
		if restart == "" {
			restart = "unless-stopped"
		}
		switch restart {
		case "always", "unless-stopped", "no", "on-failure":
		default:
			return nil
		}
		args := []string{"run", "--detach", "--restart=" + restart, "--name", r.Name}
		if strings.HasPrefix(r.Image, "sha256:") {
			if !dockerImageID.MatchString(r.Image) {
				return nil
			}
			args = append(args, "--pull=never")
		}
		// Zero leaves the resource under the VM's existing limits.
		if r.CPUPercent > 10000 || r.MemoryMiB > 1048576 || (r.MemoryMiB != 0 && r.MemoryMiB < 6) {
			return nil
		}
		if r.CPUPercent > 0 {
			args = append(args, "--cpus", strconv.FormatFloat(float64(r.CPUPercent)/100, 'f', 2, 64))
		}
		if r.MemoryMiB > 0 {
			args = append(args, "--memory", strconv.Itoa(int(r.MemoryMiB))+"m")
		}
		// Reject partial pairs, repeated host ports and duplicate mount targets.
		ports := map[string]bool{}
		addPort := func(host, container uint16, protocol string) bool {
			if host == 0 || container == 0 || (protocol != "tcp" && protocol != "udp") {
				return false
			}
			key := strconv.Itoa(int(host)) + "/" + protocol
			if ports[key] {
				return false
			}
			ports[key] = true
			args = append(args, "--publish", strconv.Itoa(int(host))+":"+strconv.Itoa(int(container))+"/"+protocol)
			return true
		}
		if r.Port != 0 && !addPort(r.Port, r.Target, "tcp") {
			return nil
		}
		for line := range strings.Lines(r.ExtraPorts) {
			value, proto, ok := strings.Cut(strings.TrimSpace(line), "/")
			if !ok {
				proto = "tcp"
			}
			from, to, _ := strings.Cut(value, ":")
			h, e1 := strconv.ParseUint(from, 10, 16)
			c, e2 := strconv.ParseUint(to, 10, 16)
			if e1 != nil || e2 != nil || len(ports) >= 16 || !addPort(uint16(h), uint16(c), proto) {
				return nil
			}
		}
		mounts := map[string]bool{}
		addVolume := func(name, path string) bool {
			if !dockerName.MatchString(name) || len(path) > 255 || !dockerMount.MatchString(path) || mounts[path] {
				return false
			}
			mounts[path] = true
			args = append(args, "--mount", "type=volume,source="+name+",target="+path)
			return true
		}
		if r.Volume != "" && !addVolume(r.Volume, r.Mount) {
			return nil
		}
		for line := range strings.Lines(r.ExtraVolumes) {
			name, path, _ := strings.Cut(strings.TrimSpace(line), ":")
			if len(mounts) >= 16 || !addVolume(name, path) {
				return nil
			}
		}
		keys := map[string]bool{}
		for line := range strings.Lines(r.Environment) {
			pair := strings.TrimSuffix(line, "\n")
			key, _, ok := strings.Cut(pair, "=")
			if !ok || !envKey.MatchString(key) || strings.ContainsAny(pair, "\x00\r") || keys[key] || len(keys) >= 32 {
				return nil
			}
			keys[key] = true
			args = append(args, "--env", pair)
		}
		return append(args, r.Image)
	case "images":
		if r != (DockerRequest{Action: "images"}) {
			return nil
		}
		return []string{"image", "ls", "--no-trunc", "--format", "{{json .}}"}
	case "remove-image":
		if !dockerImageID.MatchString(r.ID) || r != (DockerRequest{Action: r.Action, ID: r.ID}) {
			return nil
		}
		return []string{"image", "rm", "--no-prune", r.ID}
	case "list":
		if r != (DockerRequest{Action: "list"}) {
			return nil
		}
		return []string{"ps", "--all", "--no-trunc", "--format", "{{json .}}"}
	case "start", "stop", "restart", "remove", "logs":
		if !dockerID.MatchString(r.ID) || r != (DockerRequest{Action: r.Action, ID: r.ID}) {
			return nil
		}
		switch r.Action {
		case "remove":
			return []string{"rm", r.ID}
		case "logs":
			return []string{"logs", "--tail", "100", r.ID}
		default:
			return []string{r.Action, r.ID}
		}
	}
	return nil
}

func (r DockerRequest) parse(out, stderr []byte, failed, truncated bool) DockerResult {
	res := DockerResult{Failed: failed, Truncated: truncated}
	if failed || r.Action == "logs" {
		res.Output = strings.TrimSpace(string(out) + "\n" + string(stderr))
	} else if r.Action == "images" {
		if truncated {
			return DockerResult{Failed: true, Truncated: true}
		}
		for line := range strings.Lines(string(out)) {
			var item DockerLocalImage
			if json.Unmarshal([]byte(line), &item) != nil || !dockerImageID.MatchString(item.ID) || item.Repository == "" || item.Tag == "" {
				return DockerResult{Failed: true}
			}
			res.Images = append(res.Images, item)
		}
	} else if r.Action == "list" {
		if truncated {
			return DockerResult{Failed: true, Truncated: true}
		}
		for line := range strings.Lines(string(out)) {
			var item DockerContainer
			if json.Unmarshal([]byte(line), &item) != nil || !dockerID.MatchString(item.ID) || item.Names == "" {
				return DockerResult{Failed: true}
			}
			res.Containers = append(res.Containers, item)
		}
	}
	return res
}
