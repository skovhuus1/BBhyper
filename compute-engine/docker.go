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
	Action string `json:"action"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Image  string `json:"image,omitempty"`
	Port   uint16 `json:"port,omitempty"`
	Target uint16 `json:"target,omitempty"`
	Volume string `json:"volume,omitempty"`
	Mount  string `json:"mount,omitempty"`
}
type DockerContainer struct {
	ID     string
	Names  string
	Image  string
	State  string
	Status string
	Ports  string
}
type DockerResult struct {
	Containers []DockerContainer `json:"containers,omitempty"`
	Output     string            `json:"output,omitempty"`
	Failed     bool              `json:"failed,omitempty"`
	Truncated  bool              `json:"truncated,omitempty"`
}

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
		args := []string{"run", "--detach", "--restart=unless-stopped", "--name", r.Name}
		if r.Port != 0 {
			args = append(args, "--publish", strconv.Itoa(int(r.Port))+":"+strconv.Itoa(int(r.Target))+"/tcp")
		}
		if r.Volume != "" {
			if !dockerName.MatchString(r.Volume) || len(r.Mount) > 255 || !dockerMount.MatchString(r.Mount) {
				return nil
			}
			args = append(args, "--mount", "type=volume,source="+r.Volume+",target="+r.Mount)
		}
		return append(args, r.Image)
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
