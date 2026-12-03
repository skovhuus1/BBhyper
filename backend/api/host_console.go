package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"virtualization-platform/backend/agent"
)

const hostConsolePermission = "hosts.console.root"

func (s *Server) hostConsole(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeConsole(w, r, hostConsolePermission)
	if !ok {
		return
	}
	hostID := r.PathValue("id")
	if !agent.ValidID(hostID) {
		writeError(w, http.StatusBadRequest, "invalid_host", "The host identifier is invalid.")
		return
	}
	browser, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{s.origin}})
	if err != nil {
		return
	}
	defer browser.CloseNow()
	browser.SetReadLimit(agent.ConsoleMessageLimit)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connect, stopConnect := context.WithTimeout(ctx, 10*time.Second)
	host, err := s.inventory.OpenHostConsole(connect, user.OrganizationID, hostID)
	stopConnect()
	if err != nil {
		var failure agent.VMError
		var httpFailure *agent.HTTPError
		switch {
		case errors.As(err, &failure) && failure.Code == "host_not_found":
			_ = browser.Close(consoleNotFound, "Host not found")
		case errors.As(err, &httpFailure) && httpFailure.Status == http.StatusConflict:
			_ = browser.Close(consoleBusy, "All host console sessions are in use")
		default:
			_ = browser.Close(consoleUnavailable, "Host console unavailable")
		}
		return
	}
	defer host.CloseNow()

	if err := s.auditConsole(ctx, user, hostID, "host.console.open"); err != nil {
		s.log.Error("could not audit host console opening", "error", err.Error())
		_ = browser.Close(consoleUnavailable, "Host console unavailable")
		return
	}
	defer func() {
		if err := s.auditConsole(context.Background(), user, hostID, "host.console.close"); err != nil {
			s.log.Error("could not audit host console closing", "error", err.Error())
		}
	}()

	start, stopStart := context.WithTimeout(ctx, 5*time.Second)
	err = browser.Write(start, websocket.MessageText, []byte("ready"))
	stopStart()
	if err != nil {
		return
	}

	token := s.sessionToken(r)
	status := relayConsole(ctx, browser, host, func(check context.Context) bool {
		current, err := s.auth.CurrentUser(check, token)
		return err == nil && current.ID == user.ID && current.OrganizationID == user.OrganizationID && current.Can(hostConsolePermission)
	})
	_ = host.CloseNow()
	if status == consoleDenied {
		_ = browser.Close(status, "Console permission expired")
	} else {
		_ = browser.Close(status, "Console disconnected")
	}
}
