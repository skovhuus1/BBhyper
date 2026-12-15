package compute

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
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

func TestDisposableDocker(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DOCKER") != "1" {
		t.Skip("requires disposable Docker runner")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	run := func(r DockerRequest) DockerResult {
		t.Helper()
		if !r.Valid() {
			t.Fatal(r)
		}
		out, err := exec.CommandContext(ctx, "docker", r.arguments()...).Output()
		if err != nil {
			t.Fatal(err)
		}
		res := r.parse(out, nil, false, false)
		if res.Failed {
			t.Fatal("parse", string(out))
		}
		return res
	}
	name := "bbh-" + NewID()
	defer func() {
		exec.Command("docker", "rm", "-f", name).Run()
		exec.Command("docker", "volume", "rm", name).Run()
	}()
	run(DockerRequest{Action: "create", Name: name, Image: "bbh-docker-ci:local", Volume: name, Mount: "/data", Port: 48812, Target: 80})
	lookup := func() DockerContainer {
		for _, c := range run(DockerRequest{Action: "list"}).Containers {
			if c.Names == name {
				return c
			}
		}
		return DockerContainer{}
	}
	item := lookup()
	if item.State != "running" || !strings.Contains(item.Ports, "48812") {
		t.Fatal(item)
	}
	for _, action := range []string{"stop", "start", "restart", "stop"} {
		run(DockerRequest{Action: action, ID: item.ID})
	}
	if lookup().State != "exited" || !strings.Contains(run(DockerRequest{Action: "logs", ID: item.ID}).Output, "ready") {
		t.Fatal("status or logs")
	}
	run(DockerRequest{Action: "remove", ID: item.ID})
	if lookup().ID != "" || exec.CommandContext(ctx, "docker", "volume", "inspect", name).Run() != nil {
		t.Fatal("removal must retain named volume")
	}
}
