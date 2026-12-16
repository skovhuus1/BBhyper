package compute

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	netengine "virtualization-platform/network-engine"
)

func TestNativeGuestAgentChannel(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if image == "" {
		t.Skip("requires the Linux guest-agent fixture")
	}
	t.Run("with isolated network", func(t *testing.T) { testNativeGuestAgentChannel(t, image, true) })
	t.Run("without a network device", func(t *testing.T) { testNativeGuestAgentChannel(t, image, false) })
}

func testNativeGuestAgentChannel(t *testing.T, image string, network bool) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 65*time.Second)
	defer stop()
	paths, err := os.MkdirTemp("", "bbh-ga-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(paths)
	disk, monitor := filepath.Join(paths, "disk.qcow2"), filepath.Join(paths, "qmp.sock")
	if output, err := exec.CommandContext(ctx, imageTool, "create", "-f", "qcow2", disk, "64M").CombinedOutput(); err != nil {
		t.Fatalf("create fixture guest disk: %v: %s", err, output)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Guest agent fixture",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	original, err := qemuArguments(vm, disk, monitor, image, "tcg")
	if err != nil || strings.Contains(strings.Join(original, " "), "org.qemu.guest_agent.0") {
		t.Fatalf("an existing VM acquired another virtual device: %v, %v", original, err)
	}
	vm.GuestAgentEnabled = true
	args, err := qemuArguments(vm, disk, monitor, image, "tcg")
	if err != nil {
		t.Fatal(err)
	}
	// Give the fixture a NIC with an isolated user network. The production
	// guest-agent connection still uses its private virtio serial channel.
	if network {
		nic := slices.Index(args, "-nic")
		if nic < 0 {
			t.Fatalf("could not select the fixture NIC in %v", args)
		}
		args[nic+1] = "user,model=virtio-net-pci,restrict=on,mac=" + netengine.MAC(vm.ID)
		vm.NetworkVLAN = 1
	}
	console := filepath.Join(paths, "offline-console.log")
	if !network {
		serial := slices.Index(args, "-serial")
		if serial < 0 {
			t.Fatal("missing serial console without network")
		}
		args[serial+1] = "file:" + console
	}
	guest, err := startQEMU(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	exit := make(chan error, 1)
	go func() {
		exit <- guest.Wait()
		close(exit)
	}()
	defer func() {
		_ = guest.Process.Kill()
		<-exit
	}()
	deadline := time.Now().Add(45 * time.Second)
	for {
		report, err := readGuestAgent(ctx, vm, monitor, true)
		if err == nil && report.State == GuestAgentResponsive {
			if !report.Valid(vm.ID) || !report.AddressesKnown {
				t.Fatalf("QEMU Guest Agent did not provide a valid address observation: %+v", report)
			}
			if report.AgentVersion == "" || report.OSName == "" || report.KernelRelease == "" {
				t.Fatalf("QEMU Guest Agent did not describe the fixture OS: %+v", report)
			}
			if network && (report.AdapterMAC != netengine.MAC(vm.ID) ||
				!slices.Contains(report.Addresses, "192.0.2.15/24") || !slices.Contains(report.AdapterAddresses, "192.0.2.15/24") ||
				!slices.Contains(report.AdapterAddresses, "2001:db8::15/64")) {
				t.Fatalf("QEMU Guest Agent did not provide the fixture address: %+v", report)
			}
			if !network && (len(report.Addresses) != 0 || report.AdapterMAC != "" || len(report.AdapterAddresses) != 0) {
				t.Fatalf("a guest without a network device reported usable addresses: %+v", report)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("QEMU Guest Agent did not become responsive: %+v, %v", report, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !network {
		data, err := os.ReadFile(console)
		if err != nil || !strings.Contains(string(data), "BBHYPER_OFFLINE_GUEST_CONSOLE_OK") {
			t.Fatalf("no guest output on serial console without network: %v", err)
		}
	}
	policy := HealthPolicy{Failures: 2, OnHeartbeat: "heartbeat", OnApplication: "app"}
	policy.Check.Application = "/bin/busybox"
	policy.Check.Arguments = []string{"false"}
	policy.Check.TimeoutSeconds = 5
	var monitorState guestHealth
	var actions []string
	checkHealth := func(want string) {
		state, e := probeGuest(ctx, vm, policy, monitor)
		if e != nil || state != want {
			t.Fatalf("guest probe %s wanted %s: %v", state, want, e)
		}
		for range 3 {
			if err := monitorState.observe(policy, state, func(_ string, action string) error { actions = append(actions, action); return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkHealth("application_failed")
	policy.Check.Arguments = []string{"true"}
	checkHealth("healthy")
	socketPath := guestAgentSocket(monitor)
	if err := os.Rename(socketPath, socketPath+".offline"); err != nil {
		t.Fatal(err)
	}
	checkHealth("heartbeat_lost")
	if err := os.Rename(socketPath+".offline", socketPath); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(actions, []string{"app", "", "heartbeat"}) {
		t.Fatal(actions)
	}
	if err := Apply(ctx, monitor, "pause"); err != nil {
		t.Fatal(err)
	}
	report, err := readGuestAgent(ctx, vm, monitor, true)
	if err != nil || report.State != GuestAgentInactive || !report.Valid(vm.ID) || len(report.Addresses) != 0 {
		t.Fatalf("a paused VM retained live guest-agent status: %+v, %v", report, err)
	}
	vm.GuestAgentEnabled = false
	report, err = readGuestAgent(ctx, vm, monitor, true)
	if err != nil || report.State != GuestAgentDisabled || !report.Valid(vm.ID) {
		t.Fatalf("a VM with a disabled guest-agent channel was probed: %+v, %v", report, err)
	}
	if err := Apply(ctx, monitor, "resume"); err != nil {
		t.Fatal(err)
	}
	vm.GuestAgentEnabled = true
	if !tryGuestAgentShutdown(ctx, vm, monitor) {
		t.Fatal("the available guest agent did not receive shutdown")
	}
	select {
	case err := <-exit:
		if err != nil {
			t.Fatalf("QEMU did not exit cleanly after guest shutdown: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("sending the guest-agent request did not stop QEMU")
	}
}

func TestGuestAgentShutdownSkipsDisabledCommand(t *testing.T) {
	directory, err := os.MkdirTemp("", "bbh-ga-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	monitor := filepath.Join(directory, "qmp.sock")
	server, err := net.Listen("unix", guestAgentSocket(monitor))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	served := make(chan error, 1)
	go func() {
		connection, err := server.Accept()
		if err != nil {
			served <- err
			return
		}
		defer connection.Close()
		defer func() { served <- err }()
		if err = connection.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
			return
		}
		input := bufio.NewReader(connection)
		var syncRequest struct {
			Arguments struct {
				ID uint64 `json:"id"`
			} `json:"arguments"`
		}
		syncLine, readErr := input.ReadBytes('\n')
		if readErr != nil || len(syncLine) == 0 || syncLine[0] != 0xff {
			err = fmt.Errorf("expected a delimited guest-agent handshake: %v", readErr)
			return
		}
		if err = json.Unmarshal(syncLine[1:], &syncRequest); err != nil {
			return
		}
		if _, err = fmt.Fprintf(connection, "\xff{\"return\":%d}\n", syncRequest.Arguments.ID); err != nil {
			return
		}
		info, readErr := input.ReadString('\n')
		if readErr != nil || info != "{\"execute\":\"guest-info\"}\n" {
			err = fmt.Errorf("unexpected guest-agent discovery %q: %v", info, readErr)
			return
		}
		if _, err = io.WriteString(connection, "{\"return\":{\"supported_commands\":[{\"name\":\"guest-shutdown\",\"enabled\":false}]}}\n"); err != nil {
			return
		}
		if line, readErr := input.ReadString('\n'); !errors.Is(readErr, io.EOF) || line != "" {
			err = fmt.Errorf("disabled guest command was sent: %q, %v", line, readErr)
		}
	}()
	vm := Definition{ID: NewID(), GuestAgentEnabled: true}
	if tryGuestAgentShutdown(t.Context(), vm, monitor) {
		t.Fatal("a disabled guest-agent command was considered dispatched")
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

func TestGuestAgentAddressesIdentifyObservedAdapter(t *testing.T) {
	vm := NewID()
	mac := netengine.MAC(vm)
	foreign := `{"hardware-address":"02:42:00:00:00:01","ip-addresses":[{"ip-address":"192.0.2.19","prefix":24}]}`
	for _, test := range []struct {
		name, devices, adapterMAC string
		adapterAddresses          []string
	}{
		{"foreign adapter only", foreign, "", nil},
		{"adapter without addresses", foreign + `,{"hardware-address":"` + mac + `"}`, mac, nil},
		{"adapter with IPv4 and IPv6", foreign + `,{"hardware-address":"` + strings.ToUpper(mac) +
			`","ip-addresses":[{"ip-address":"192.0.2.15","prefix":24},{"ip-address":"2001:db8::15","prefix":64}]}`,
			mac, []string{"192.0.2.15/24", "2001:db8::15/64"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			connection, peer := net.Pipe()
			defer connection.Close()
			defer peer.Close()
			wireReply := `{"return":[` + test.devices + "]}\n"
			client := &guestAgent{connection: connection, input: bufio.NewReader(strings.NewReader(wireReply)), output: json.NewEncoder(io.Discard)}
			report := GuestAgentReport{VMID: vm, State: GuestAgentResponsive}
			report.readAddresses(client, mac, "")
			if !report.Valid(vm) || !report.AddressesKnown || !slices.Contains(report.Addresses, "192.0.2.19/24") ||
				report.AdapterMAC != test.adapterMAC || !slices.Equal(report.AdapterAddresses, test.adapterAddresses) {
				t.Fatalf("reported the wrong adapter or addresses: %+v", report)
			}
		})
	}
}

func TestGuestAgentAddressesIdentifyMultipleAdapters(t *testing.T) {
	vm := NewID()
	primary, secondary := netengine.MAC(vm), netengine.MAC(netengine.VMPortID(vm, 1))
	adapters, err := NewVMAdditionalNetworkAdapters([]VMNetworkAdapter{{VMPort: netengine.VMPort{
		Slot: 1, VLAN: 191, Generation: strings.Repeat("a", 64),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	reply := `{"return":[{"hardware-address":"` + primary + `","ip-addresses":[{"ip-address":"192.0.2.15","prefix":24}]},` +
		`{"hardware-address":"` + secondary + `","ip-addresses":[{"ip-address":"198.51.100.15","prefix":24}]}]}` + "\n"
	connection, peer := net.Pipe()
	defer connection.Close()
	defer peer.Close()
	client := &guestAgent{connection: connection, input: bufio.NewReader(strings.NewReader(reply)), output: json.NewEncoder(io.Discard)}
	report := GuestAgentReport{VMID: vm, State: GuestAgentResponsive}
	report.readAddresses(client, primary, adapters)
	if !report.Valid(vm) || report.AdapterMAC != primary || !slices.Equal(report.AdapterAddresses, []string{"192.0.2.15/24"}) ||
		len(report.AdditionalAdapters) != 1 || report.AdditionalAdapters[0].MAC != secondary ||
		!slices.Equal(report.AdditionalAdapters[0].Addresses, []string{"198.51.100.15/24"}) {
		t.Fatalf("guest addresses not associated with the expected adapters: %+v", report)
	}
	report.AdditionalAdapters[0].MAC = primary
	if report.Valid(vm) {
		t.Fatal("accepted a primary MAC on a secondary adapter")
	}
}

func TestGuestAgentReportRejectsUnboundAddresses(t *testing.T) {
	vm := NewID()
	report := GuestAgentReport{VMID: vm, State: GuestAgentResponsive, AddressesKnown: true, Addresses: []string{"192.0.2.15/24"}}
	if !report.Valid(vm) || report.Valid(NewID()) {
		t.Fatal("address report was not bound to the selected guest")
	}
	report.Addresses = append(report.Addresses, "127.0.0.1/8")
	if report.Valid(vm) {
		t.Fatal("address report exposed a loopback address")
	}
}
