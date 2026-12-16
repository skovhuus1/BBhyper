package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

type Status struct {
	State              string                   `json:"status"`
	Running            bool                     `json:"running"`
	StorageFault       string                   `json:"storageFault,omitempty"`
	SystemDiskDiscard  *bool                    `json:"systemDiskDiscard,omitempty"`
	MemoryActualBytes  uint64                   `json:"memoryActualBytes,omitempty"`
	ActualVCPUs        uint                     `json:"actualVcpus,omitempty"`
	InstalledMemoryMiB uint64                   `json:"installedMemoryMiB,omitempty"`
	AttachedDataDisks  [MaxVMDataDiskSlots]bool `json:"attachedDataDisks,omitzero"`
}

type runtimeObservation struct {
	systemDisk    bool
	memoryBalloon bool
	vcpus         bool
	memoryHotplug MemoryHotplug
	dataDisks     VMDataDisks
}

type reply struct {
	ID     int             `json:"id"`
	QMP    json.RawMessage `json:"QMP"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
	Result json.RawMessage `json:"return"`
	Error  *struct {
		Class string `json:"class"`
	} `json:"error"`
}

type qmpRejection struct {
	command string
	class   string
}

func (e qmpRejection) Error() string { return fmt.Sprintf("QMP rejected %s (%s)", e.command, e.class) }

type qmp struct {
	conn       net.Conn
	request    *json.Encoder
	reply      *json.Decoder
	nextID     int
	watchReset bool
	sawReset   bool
}

type qmpRequest struct {
	Command   string `json:"execute"`
	Arguments any    `json:"arguments,omitempty"`
	ID        int    `json:"id"`
}

type qmpFD struct {
	FD     int    `json:"fd"`
	Opaque string `json:"opaque"`
}

func (m *qmp) fdSet(id int) ([]qmpFD, bool, error) {
	var sets []struct {
		ID  int     `json:"fdset-id"`
		FDs []qmpFD `json:"fds"`
	}
	if err := m.call("query-fdsets", &sets); err != nil {
		return nil, false, err
	}
	for _, set := range sets {
		if set.ID == id {
			return set.FDs, true, nil
		}
	}
	return nil, false, nil
}

func State(ctx context.Context, socket string) (Status, error) {
	return readState(ctx, socket, runtimeObservation{})
}

func StateWithSystemDisk(ctx context.Context, socket string) (Status, error) {
	return readState(ctx, socket, runtimeObservation{systemDisk: true})
}

func ObserveVMRuntime(ctx context.Context, vm Definition) (Status, error) {
	return readState(ctx, SocketPath(vm.ID), runtimeObservation{
		systemDisk: true, memoryBalloon: vm.MemoryBalloon.MinimumMiB != 0,
		vcpus: vm.CPUHotplugCapacity != 0, memoryHotplug: vm.MemoryHotplug, dataDisks: vm.DataDisks,
	})
}

func readState(ctx context.Context, socket string, observe runtimeObservation) (Status, error) {
	if _, err := os.Lstat(socket); errors.Is(err, os.ErrNotExist) {
		return Status{State: "stopped"}, nil
	} else if err != nil {
		return Status{State: "unknown"}, err
	}
	var state Status
	err := withMonitor(ctx, socket, func(monitor *qmp) error {
		if err := monitor.call("query-status", &state); err != nil {
			return err
		}
		if !state.Running && (state.State == "prelaunch" || state.State == "restore-vm") && loadedCheckpoint(ctx, socket) {
			state.State = "paused"
		}
		if state.State == "io-error" {
			state.StorageFault = "io-error"
			var devices []struct {
				IOStatus string `json:"io-status"`
			}
			if err := monitor.call("query-block", &devices); err == nil {
				for _, device := range devices {
					if device.IOStatus == "nospace" {
						state.StorageFault = "no-space"
						break
					}
				}
			}
		}
		if state.State != "running" && state.State != "paused" {
			return nil
		}
		if observe.vcpus {
			if actual, err := monitor.cpuCount(); err == nil {
				state.ActualVCPUs = actual
			}
		}
		if observe.memoryBalloon {
			if actual, err := queryMemoryBalloon(monitor); err == nil {
				state.MemoryActualBytes = actual
			}
		}
		if observe.memoryHotplug.CapacityMiB != 0 {
			if actual, err := monitor.memoryHotplugLayout(observe.memoryHotplug); err == nil {
				state.InstalledMemoryMiB = actual
			}
		}
		if observe.systemDisk {
			var discard *bool
			err := monitor.callWith("qom-get", map[string]string{
				"path": "/machine/peripheral/" + systemDiskDevice + "/virtio-backend", "property": "discard",
			}, &discard)
			if err == nil {
				state.SystemDiskDiscard = discard
			}
		}
		for slot, disk := range observe.dataDisks {
			if disk == (VMDataDisk{}) {
				continue
			}
			if actual, err := monitor.dataDiskLayout(disk); err == nil {
				state.AttachedDataDisks[slot] = actual.attached
			}
		}
		return nil
	})
	if err != nil || state.State == "" {
		if err == nil {
			err = errors.New("QMP response did not contain VM state")
		}
		return Status{State: "unknown"}, err
	}
	return state, nil
}

func Apply(ctx context.Context, socket, action string) error {
	var command string
	switch action {
	case "pause":
		command = "stop"
	case "resume":
		command = "cont"
	case "shutdown":
		command = "system_powerdown"
	default:
		return errors.New("unknown VM action")
	}
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		return monitor.call(command, nil)
	})
}

func SocketPath(id string) string { return filepath.Join("/run/bbhyper-guest-"+id, "qmp.sock") }

func SerialSocketPath(id string) string { return serialSocketForMonitor(SocketPath(id)) }

func GraphicalSocketPath(id string) string { return graphicalSocketForMonitor(SocketPath(id)) }

func serialSocketForMonitor(socket string) string {
	return filepath.Join(filepath.Dir(socket), "serial.sock")
}

func graphicalSocketForMonitor(socket string) string {
	return filepath.Join(filepath.Dir(socket), "vnc.sock")
}

var errMonitorGreeting = errors.New("invalid QMP server greeting")

func withMonitor(ctx context.Context, socket string, operation func(*qmp) error) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	monitor, closeMonitor, err := openMonitor(ctx, socket)
	if errors.Is(err, errMonitorGreeting) {
		// Reconnect once if QEMU closed the stream or sent a stale frame while
		// replacing the previous client. No command has been sent yet.
		retry := time.NewTimer(25 * time.Millisecond)
		defer retry.Stop()
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-retry.C:
		}
		monitor, closeMonitor, err = openMonitor(ctx, socket)
	}
	if err != nil {
		return err
	}
	defer closeMonitor()
	if err := monitor.call("qmp_capabilities", nil); err != nil {
		return err
	}
	return operation(monitor)
}

func openMonitor(ctx context.Context, socket string) (*qmp, func(), error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	closeMonitor := func() {
		stop()
		_ = conn.Close()
	}
	monitor := &qmp{
		conn:    conn,
		request: json.NewEncoder(conn),
		reply:   json.NewDecoder(io.LimitReader(conn, 1024*1024)),
	}
	var greeting reply
	if err := monitor.reply.Decode(&greeting); err != nil {
		closeMonitor()
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			err = errors.Join(errMonitorGreeting, err)
		}
		return nil, nil, err
	}
	if len(greeting.QMP) == 0 || string(greeting.QMP) == "null" {
		closeMonitor()
		return nil, nil, errMonitorGreeting
	}
	return monitor, closeMonitor, nil
}

func (m *qmp) call(command string, result any) error {
	return m.callWith(command, nil, result)
}

func (m *qmp) callWith(command string, arguments any, result any) error {
	if err := m.request.Encode(m.nextRequest(command, arguments)); err != nil {
		return err
	}
	return m.awaitResult(command, result)
}

func (m *qmp) nextRequest(command string, arguments any) qmpRequest {
	m.nextID++
	return qmpRequest{command, arguments, m.nextID}
}

func (m *qmp) awaitResult(command string, result any) error {
	for {
		response, err := m.readReply()
		if err != nil {
			return err
		}
		if response.Event != "" {
			continue
		}
		if response.ID != m.nextID {
			return errors.New("QMP returned an unexpected response ID")
		}
		if response.Error != nil {
			return qmpRejection{command: command, class: response.Error.Class}
		}
		if len(response.Result) == 0 {
			return errors.New("QMP response did not contain a result")
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(response.Result, result)
	}
}

func (m *qmp) readReply() (reply, error) {
	var response reply
	err := m.reply.Decode(&response)
	if err == nil && m.watchReset && response.Event == "RESET" {
		var event struct {
			Guest *bool `json:"guest"`
		}
		if json.Unmarshal(response.Data, &event) == nil && event.Guest != nil && !*event.Guest {
			m.sawReset = true
		}
	}
	return response, err
}
