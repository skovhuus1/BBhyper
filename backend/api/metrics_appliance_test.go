package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backend/inventory"
)

func TestInstalledMetricHistory(t *testing.T) {
	origin := os.Getenv("BBHYPER_CI_METRICS_ORIGIN")
	if origin == "" {
		t.Skip("requires the installed BBHyper appliance")
	}
	cookie, vmID := os.Getenv("BBHYPER_CI_METRICS_COOKIE"), os.Getenv("BBHYPER_CI_METRICS_VM")
	client := applianceHTTPClient(t, os.Getenv("BBHYPER_CI_METRICS_CERT"))
	fetch := func(path string, value any) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Cookie", cookie)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("metrics API returned status %d", response.StatusCode)
		}
		if err := json.NewDecoder(response.Body).Decode(value); err != nil {
			t.Fatal(err)
		}
	}
	var data inventory.Inventory
	fetch("/inventory", &data)
	var host, vm inventory.ObservedResource
	for _, resource := range data.Resources {
		switch {
		case resource.Kind == "host":
			host = resource
		case resource.Kind == "vm" && resource.ExternalID == vmID:
			vm = resource
		}
	}
	if host.ID == "" || host.TotalMemory == nil || vm.ID == "" {
		t.Fatal("the test host or VM is missing in inventory")
	}

	ctx, stop := context.WithTimeout(t.Context(), 45*time.Second)
	defer stop()
	loadStart := time.Now()
	scratch, err := os.CreateTemp("", "bbhyper-metric-load-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(scratch.Name())
	loadError := make(chan error, 1)
	defer func() {
		stop()
		<-loadError
	}()
	go func() {
		defer close(loadError)
		defer scratch.Close()
		buf := make([]byte, 2<<20)
		lastWrite := time.Time{}
		for ctx.Err() == nil {
			sum := sha256.Sum256(buf)
			copy(buf, sum[:])
			if time.Since(lastWrite) < 400*time.Millisecond {
				continue
			}
			if _, err := scratch.WriteAt(buf, 0); err != nil {
				loadError <- err
				return
			}
			if err := scratch.Sync(); err != nil {
				loadError <- err
				return
			}
			lastWrite = time.Now()
		}
	}()

	read := func(id string) inventory.MetricHistory {
		t.Helper()
		var history inventory.MetricHistory
		fetch("/inventory/"+id+"/metrics?period=1h", &history)
		return history
	}
	var hostHistory inventory.MetricHistory
	for ctx.Err() == nil {
		hostHistory = read(host.ID)
		if hostHistory.LastSampleAt != nil && hostHistory.LastSampleAt.After(loadStart.Add(time.Second)) {
			break
		}
		select {
		case err := <-loadError:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	if hostHistory.Stale || hostHistory.LastSampleAt == nil || !hostHistory.LastSampleAt.After(loadStart) || hostHistory.RetentionDays != 30 {
		t.Fatalf("no fresh host sample under load: %+v", hostHistory)
	}
	hasCPU, hasDisk, hasRAM := false, false, false
	for _, point := range hostHistory.Points {
		if point.At.Before(loadStart.Truncate(time.Minute)) {
			continue
		}
		hasCPU = hasCPU || (point.CPUPercent != nil && *point.CPUPercent > 0 && *point.CPUPercent <= 100)
		hasDisk = hasDisk || (point.DiskWriteBytesPS != nil && *point.DiskWriteBytesPS > 0)
		hasRAM = hasRAM || (point.MemoryBytes != nil && *point.MemoryBytes > 0 && *point.MemoryBytes <= float64(*host.TotalMemory))
	}
	if !hasCPU || !hasDisk || !hasRAM {
		t.Fatalf("incomplete host load metrics: CPU=%t disk=%t RAM=%t", hasCPU, hasDisk, hasRAM)
	}
	if vm.Status != "running" {
		return
	}
	group, err := exec.Command("/usr/bin/systemctl", "show", "-p", "ControlGroup", "--value", "bbhyper-vm@"+vmID+".service").Output()
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(strings.TrimSpace(string(group)), "/"), "memory.current"))
	if err != nil {
		t.Fatal(err)
	}
	memory, err := strconv.ParseFloat(strings.TrimSpace(string(current)), 64)
	if err != nil || memory <= 0 {
		t.Fatalf("invalid VM cgroup RAM counter %q: %v", current, err)
	}
	vmHistory := read(vm.ID)
	for _, point := range vmHistory.Points {
		if point.CPUPercent != nil && point.MemoryBytes != nil && *point.MemoryBytes > memory/2 && *point.MemoryBytes < memory*2 {
			return
		}
	}
	t.Fatalf("the running guest did not report CPU and RAM comparable to its cgroup (%g bytes)", memory)
}
