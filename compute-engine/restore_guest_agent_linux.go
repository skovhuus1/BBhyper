package compute

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"time"
)

func withRestoreGuestAgent(ctx context.Context, socket string, run func(*restoreGuestAgent) error) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	stream := bufio.NewReader(io.LimitReader(conn, 1<<20))
	agent := &restoreGuestAgent{connection: conn, input: stream, output: json.NewEncoder(conn)}
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	var random [8]byte
	rand.Read(random[:])
	token := binary.BigEndian.Uint64(random[:]) & math.MaxInt64
	if _, err := conn.Write([]byte{0xff}); err != nil {
		return err
	}
	if err := agent.send("guest-sync-delimited", map[string]any{"id": token}); err != nil {
		return err
	}
	for {
		line, err := stream.ReadBytes('\n')
		if err != nil {
			return err
		}
		index := bytes.LastIndexByte(line, 0xff)
		if index < 0 {
			continue
		}
		var response reply
		var echoed uint64
		if json.Unmarshal(line[index+1:], &response) == nil &&
			json.Unmarshal(response.Result, &echoed) == nil && echoed == token {
			return run(agent)
		}
	}
}

type restoreGuestAgent struct {
	connection net.Conn
	input      *bufio.Reader
	output     *json.Encoder
}

func (agent *restoreGuestAgent) send(command string, arguments any) error {
	return agent.output.Encode(struct {
		Command   string `json:"execute"`
		Arguments any    `json:"arguments,omitempty"`
	}{command, arguments})
}

func (agent *restoreGuestAgent) call(command string, arguments any, result any) error {
	if err := agent.connection.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if err := agent.send(command, arguments); err != nil {
		return err
	}
	line, err := agent.input.ReadBytes('\n')
	if err != nil {
		return err
	}
	var response reply
	if err := json.Unmarshal(line, &response); err != nil {
		return err
	}
	if response.Error != nil {
		return fmt.Errorf("guest agent rejected %s (%s)", command, response.Error.Class)
	}
	if len(response.Result) == 0 || bytes.Equal(response.Result, []byte("null")) {
		return errors.New("guest agent returned no result")
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(response.Result, result)
}

func verifyRestoreApplication(ctx context.Context, agent *restoreGuestAgent, program string, arguments []string) error {
	var started struct {
		PID int `json:"pid"`
	}
	request := map[string]any{"path": program, "capture-output": false}
	if len(arguments) != 0 {
		request["arg"] = arguments
	}
	if err := agent.call("guest-exec", request, &started); err != nil {
		return err
	}
	if started.PID <= 0 {
		return errors.New("guest agent returned an invalid application check PID")
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status struct {
			Exited bool `json:"exited"`
			Code   *int `json:"exitcode"`
		}
		if err := agent.call("guest-exec-status", map[string]any{"pid": started.PID}, &status); err != nil {
			return err
		}
		if status.Exited {
			if status.Code == nil {
				return errors.New("application check terminated without an exit code")
			}
			if *status.Code != 0 {
				return fmt.Errorf("application check exited with status %d", *status.Code)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
