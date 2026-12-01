package agent

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
)

func TestContainerJobsOnLinux(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_CONTAINER_JOBS") != "1" {
		t.Skip("requires a disposable LXC host with the native job unit")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	blocked := filepath.Join(container.Root, ".sandbox-write-test")
	if err := os.WriteFile(blocked, []byte("fixture"), 0600); err == nil {
		_ = os.Remove(blocked)
		t.Fatal("the agent could write to the container data directory")
	}
	nodeID, token := compute.NewID(), strings.Repeat("A", 43)
	open := func() (*httptest.Server, *Client) {
		t.Helper()
		provider := Linux{AgentID: nodeID, Version: "test"}
		handler, err := Handler(token, nodeID, provider.Inventory, nil, nil, nil, nil, nil, nil, nil,
			NativeOperations{ContainerJob: provider.ContainerJob})
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewTLSServer(handler)
		return server, &Client{endpoint: server.URL, token: token, client: server.Client()}
	}
	server, client := open()
	t.Cleanup(server.Close)
	poll := func(id string, input container.JobInput) container.JobStatus {
		t.Helper()
		for {
			status, err := client.ContainerJob(ctx, nodeID, id, input)
			if err != nil {
				t.Fatal(err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	expect := func(status container.JobStatus, id, state string) {
		t.Helper()
		if status.State != "completed" || status.Result == nil || *status.Result != (container.Result{ID: id, State: state}) {
			t.Fatalf("want %s for %s, got %+v", state, id, status)
		}
	}
	id := compute.NewID()
	newGuest := container.JobInput{Attempt: 1, JobSpec: container.JobSpec{ContainerID: id,
		Request: container.Request{Action: container.Create, Name: "Queued container", Template: "local-test"}}}
	status, err := client.ContainerJob(ctx, nodeID, id, newGuest)
	if err != nil || status.State != "pending" {
		t.Fatalf("initial dispatch must acknowledge pending work: %+v %v", status, err)
	}
	server.Close()
	server, client = open()
	t.Cleanup(server.Close)
	expect(poll(id, newGuest), id, "stopped")
	newGuest.Attempt++
	expect(poll(id, newGuest), id, "stopped")
	changed := newGuest
	changed.Request.Name = "Unexpected new name"
	if _, err := client.ContainerJob(ctx, nodeID, id, changed); !errors.Is(err, VMError{Code: "container_conflict"}) {
		t.Fatalf("changed request was accepted: %v", err)
	}
	for _, action := range []container.Action{container.Start, container.Freeze, container.Thaw, container.Stop} {
		input := container.JobInput{Attempt: 1, JobSpec: container.JobSpec{ContainerID: id, Request: container.Request{Action: action}}}
		expect(poll(compute.NewID(), input), id, action.ResultState())
	}
	cloneID := compute.NewID()
	clone := container.JobInput{Attempt: 1, JobSpec: container.JobSpec{ContainerID: cloneID,
		Request: container.Request{Action: container.Clone, Name: "Queued clone", Source: id}}}
	expect(poll(cloneID, clone), cloneID, "stopped")
	wrongPrivilege := container.JobInput{Attempt: 1, JobSpec: container.JobSpec{ContainerID: cloneID, TargetPrivileged: true,
		Request: container.Request{Action: container.Start}}}
	if status := poll(compute.NewID(), wrongPrivilege); status.ErrorCode != "container_privilege_changed" {
		t.Fatalf("stale privilege did not prevent host execution: %+v", status)
	}
	for _, target := range []struct{ id, name string }{{cloneID, "Queued clone"}, {id, "Queued container"}} {
		op := compute.NewID()
		input := container.JobInput{Attempt: 1, JobSpec: container.JobSpec{ContainerID: target.id,
			Request: container.Request{Action: container.Delete, Name: target.name, Confirmed: true}}}
		expect(poll(op, input), target.id, "removed")
		expect(poll(op, input), target.id, "removed")
	}
}
