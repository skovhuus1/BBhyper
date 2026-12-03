package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

const (
	consolePermission  = "vms.console"
	consoleDenied      = websocket.StatusCode(4403)
	consoleNotFound    = websocket.StatusCode(4404)
	consoleBusy        = websocket.StatusCode(4409)
	consoleUnavailable = websocket.StatusCode(4503)
)

func (s *Server) authorizeConsole(w http.ResponseWriter, r *http.Request, permission string) (auth.User, bool) {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 || origins[0] != s.origin {
		writeError(w, http.StatusForbidden, "invalid_origin", "The request origin does not match the platform.")
		return auth.User{}, false
	}
	return s.authorize(w, r, permission)
}

func (s *Server) vmConsole(w http.ResponseWriter, r *http.Request, kind agent.ConsoleKind) {
	user, ok := s.authorizeConsole(w, r, consolePermission)
	if !ok {
		return
	}
	hostID, vmID := r.PathValue("id"), r.PathValue("vm")
	if !agent.ValidID(hostID) || !agent.ValidID(vmID) {
		writeError(w, http.StatusBadRequest, "invalid_vm", "The host or VM identifier is invalid.")
		return
	}
	token := s.sessionToken(r)
	browser, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{s.origin}})
	if err != nil {
		return
	}
	defer browser.CloseNow()
	browser.SetReadLimit(agent.ConsoleMessageLimit)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connectCtx, stopConnect := context.WithTimeout(ctx, 10*time.Second)
	host, err := s.inventory.OpenConsole(connectCtx, user.OrganizationID, hostID, vmID, kind)
	stopConnect()
	if err != nil {
		var failure agent.VMError
		var httpFailure *agent.HTTPError
		switch {
		case errors.As(err, &failure) && (failure.Code == "vm_not_found" || failure.Code == "host_not_found"):
			_ = browser.Close(consoleNotFound, "VM not found")
		case errors.As(err, &httpFailure) && httpFailure.Status == http.StatusConflict:
			_ = browser.Close(consoleBusy, "Console in use")
		default:
			_ = browser.Close(consoleUnavailable, "Console unavailable")
		}
		return
	}
	defer host.CloseNow()
	auditAction := "vm.console"
	if kind == agent.GraphicalConsole {
		auditAction = "vm.console.graphical"
	}
	if err := s.auditConsole(ctx, user, vmID, auditAction+".open"); err != nil {
		s.log.Error("could not audit console opening", "error", err.Error())
		_ = browser.Close(consoleUnavailable, "Console unavailable")
		return
	}
	defer func() {
		if err := s.auditConsole(context.Background(), user, vmID, auditAction+".close"); err != nil {
			s.log.Error("could not audit console closing", "error", err.Error())
		}
	}()
	if kind == agent.SerialConsole {
		startCtx, stopStart := context.WithTimeout(ctx, 5*time.Second)
		err = browser.Write(startCtx, websocket.MessageText, []byte("ready"))
		stopStart()
		if err != nil {
			return
		}
	}
	status := relayConsole(ctx, browser, host, func(check context.Context) bool {
		current, err := s.auth.CurrentUser(check, token)
		return err == nil && current.ID == user.ID && current.OrganizationID == user.OrganizationID && current.Can(consolePermission)
	})
	_ = host.CloseNow()
	if status == consoleDenied {
		_ = browser.Close(status, "Console permission expired")
	} else {
		_ = browser.Close(status, "Console disconnected")
	}
}

func (s *Server) auditConsole(ctx context.Context, user auth.User, subjectID, action string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := s.db.Exec(ctx, `INSERT INTO audit_logs (organization_id, actor_id, subject_id, action, result)
		VALUES ($1, $2, $3, $4, 'success')`, user.OrganizationID, user.ID, subjectID, action)
	return err
}

func relayConsole(ctx context.Context, browser, host *websocket.Conn, allowed func(context.Context) bool) websocket.StatusCode {
	done := make(chan websocket.StatusCode, 2)
	go func() { done <- copyConsoleMessages(ctx, host, browser) }()
	go func() { done <- copyConsoleMessages(ctx, browser, host) }()
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case status := <-done:
			return status
		case <-ctx.Done():
			return websocket.StatusGoingAway
		case <-heartbeat.C:
			check, cancel := context.WithTimeout(ctx, 5*time.Second)
			canContinue := allowed(check)
			var err error
			if canContinue {
				err = browser.Ping(check)
				if err == nil {
					err = host.Ping(check)
				}
			}
			cancel()
			if !canContinue {
				return consoleDenied
			}
			if err != nil {
				return websocket.StatusGoingAway
			}
		}
	}
}

func copyConsoleMessages(ctx context.Context, dst, src *websocket.Conn) websocket.StatusCode {
	for {
		kind, data, err := src.Read(ctx)
		if err != nil {
			return websocket.StatusGoingAway
		}
		if kind != websocket.MessageBinary {
			return websocket.StatusUnsupportedData
		}
		write, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = dst.Write(write, websocket.MessageBinary, data)
		cancel()
		if err != nil {
			return websocket.StatusGoingAway
		}
	}
}
