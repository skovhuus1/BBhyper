package compute

import (
	"strings"
	"testing"
)

func TestDockerConstraints(t *testing.T) {
	for _, r := range []DockerRequest{
		{Action: "exec"}, {Action: "remove", ID: "web"}, {Action: "start", ID: strings.Repeat("a", 64), Name: "web"},
		{Action: "create", Name: "web", Image: "--privileged"}, {Action: "create", Name: "web", Image: "nginx", Volume: "/etc", Mount: "/data"},
		{Action: "create", Name: "web", Image: "nginx", Port: 80}, {Action: "create", Name: "web", Image: "nginx", Volume: "web", Mount: "/data,readonly"},
	} {
		if r.Valid() {
			t.Errorf("accepted %+v", r)
		}
	}
	if !(DockerRequest{Action: "create", Name: "web", Image: "nginx:alpine", Port: 8080, Target: 80, Volume: "web", Mount: "/data"}).Valid() {
		t.Fatal("valid service rejected")
	}
	list := DockerRequest{Action: "list"}
	if !list.parse([]byte("garbage"), nil, false, false).Failed || !list.parse(nil, nil, false, true).Failed {
		t.Fatal("malformed inventory presented as empty")
	}
}
