package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestUpdateHealthRequiresBootFilesForTheRunningKernel(t *testing.T) {
	const kernel = "6.12.79-amd64"
	boot := fstest.MapFS{"vmlinuz-" + kernel: {Data: []byte("kernel")},
		"initrd.img-" + kernel: {Data: []byte("initramfs")}}
	if !kernelBootFilesReady(boot, kernel) || kernelBootFilesReady(boot, "6.12.80-amd64") {
		t.Fatal("post-boot health must verify the image and initramfs of the running kernel")
	}
	boot["initrd.img-"+kernel].Data = nil
	if kernelBootFilesReady(boot, kernel) {
		t.Fatal("an empty initramfs passed the kernel check")
	}
}

func TestUpdateHealthRequiresTheEnrolledControllerAndHost(t *testing.T) {
	const node = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const boot = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	calls := 0
	handler := updateHealthHandler(node, func(_ context.Context, id string) (UpdateHostHealth, error) {
		calls++
		return UpdateHostHealth{AgentID: id, BootID: boot, Kernel: "6.12.79-amd64", KernelBootFiles: true,
			NetworkLinks: []string{"lan0"}, Services: []UpdateServiceHealth{{Unit: "bbh-agent.service", State: "active"}}}, nil
	})
	for _, trial := range []struct {
		controller bool
		id         string
		status     int
	}{{false, node, http.StatusForbidden}, {true, boot, http.StatusNotFound}, {true, node, http.StatusOK}} {
		request := httptest.NewRequest(http.MethodGet, "https://agent.example/v1/update-health/"+trial.id, nil)
		if trial.controller {
			request.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
		}
		request.SetPathValue("id", trial.id)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != trial.status {
			t.Fatalf("health probe returned %d, want %d: %s", response.Code, trial.status, response.Body)
		}
	}
	if calls != 1 {
		t.Fatalf("health probe executed %d times", calls)
	}
}
