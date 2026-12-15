package compute

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDisposableDocker(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DOCKER") != "1" {
		t.Skip("requires disposable Docker runner")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	socket := filepath.Join(dir, "ga.sock")
	ga := exec.CommandContext(ctx, "qemu-ga", "-m", "unix-listen", "-p", socket, "-t", dir, "-f", filepath.Join(dir, "ga.pid"))
	ga.Stderr = os.Stderr
	if err := ga.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = ga.Wait() }()
	for attempt := 0; attempt < 100; attempt++ {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	run := func(r DockerRequest) DockerResult {
		t.Helper()
		if !r.Valid() {
			t.Fatal(r)
		}
		res, err := dockerViaAgent(ctx, socket, r)
		if err != nil || res.Failed {
			t.Fatalf("%s via QEMU guest agent: %v %s", r.Action, err, res.Output)
		}
		return res
	}
	name := "bbh-" + NewID()
	defer func() {
		exec.Command("docker", "rm", "-f", name).Run()
		exec.Command("docker", "volume", "rm", name).Run()
	}()
	run(DockerRequest{Action: "create", Name: name, Image: "bbh-docker-ci:local", Volume: name, Mount: "/data", Port: 48812, Target: 80, CPUPercent: 50, MemoryMiB: 64})
	limits, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}", name).Output()
	if err != nil || strings.TrimSpace(string(limits)) != "500000000 67108864" {
		t.Fatalf("unexpected CPU and RAM limits: %s (%v)", limits, err)
	}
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
