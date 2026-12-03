package agent

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNativeHostConsolePTY(t *testing.T) {
	if os.Geteuid() != 0 || os.Getenv("BBHYPER_TEST_ROOT_CONSOLE") != "1" {
		t.Skip("requires explicit root-console test on Linux")
	}
	service, operator := net.Pipe()
	defer service.Close()
	defer operator.Close()
	if err := operator.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		result <- serveHostTerminal(service, service)
		_ = service.Close()
	}()
	var ready [1]byte
	if _, err := io.ReadFull(operator, ready[:]); err != nil || ready[0] != hostConsoleReady {
		t.Fatalf("root terminal did not become ready: %v", err)
	}
	output := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(operator)
		for scanner.Scan() {
			if strings.Contains(scanner.Text(), "BBHYPER_PTY_root-41 118") {
				output <- nil
				return
			}
		}
		output <- errors.Join(errors.New("root terminal did not report the expected user and size"), scanner.Err())
	}()
	writeFrame := func(data []byte) {
		t.Helper()
		frame := binary.BigEndian.AppendUint16(nil, uint16(len(data)))
		if _, err := operator.Write(append(frame, data...)); err != nil {
			t.Fatal(err)
		}
	}
	writeFrame([]byte{hostConsoleResize, 0, 118, 0, 41})
	writeFrame(append([]byte{hostConsoleInput}, []byte("printf 'BBHYPER_PTY_%s-%s\\n' \"$(id -un)\" \"$(stty size)\"\n")...))
	if err := <-output; err != nil {
		t.Fatal(err)
	}
	_ = operator.Close()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect did not stop the root terminal")
	}
}
