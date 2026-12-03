//go:build linux

package compute

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func (m *qmp) addFileToFDSet(file *os.File, set int, opaque string) error {
	conn, ok := m.conn.(*net.UnixConn)
	if !ok {
		return errors.New("QMP file descriptors require a Unix connection")
	}
	const command = "add-fd"
	request := m.nextRequest(command, struct {
		Set    int    `json:"fdset-id"`
		Opaque string `json:"opaque"`
	}{set, opaque})
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	rights := unix.UnixRights(int(file.Fd()))
	n, oob, err := conn.WriteMsgUnix(payload, rights, nil)
	runtime.KeepAlive(file)
	if err != nil {
		return err
	}
	if n == 0 || oob != len(rights) {
		return io.ErrShortWrite
	}
	if n < len(payload) {
		if _, err := conn.Write(payload[n:]); err != nil {
			return err
		}
	}
	var response struct {
		Set *int `json:"fdset-id"`
		FD  *int `json:"fd"`
	}
	if err := m.awaitResult(command, &response); err != nil {
		return err
	}
	if response.Set == nil || *response.Set != set || response.FD == nil || *response.FD < 0 {
		return errors.New("QEMU did not confirm the requested file descriptor set")
	}
	return nil
}
