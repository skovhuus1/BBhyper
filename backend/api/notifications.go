package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/notifications"
)

const (
	readAlerts          = "notifications.read"
	ackAlerts           = "notifications.ack"
	manageNotifications = "notifications.manage"
)

func (s *Server) getAlerts(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, readAlerts)
	if !ok {
		return
	}
	switch r.URL.Query().Get("view") {
	case "", "active", "history":
	default:
		s.notificationError(w, notifications.ErrInput)
		return
	}
	items, next, err := s.notifications.ListAlerts(r.Context(), user.OrganizationID, r.URL.Query().Get("before"), r.URL.Query().Get("view") == "history")
	if err != nil {
		s.notificationError(w, err)
		return
	}
	if !user.Can("tasks.read") {
		for i := range items {
			items[i].JobErrorCode = ""
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Alerts []notifications.Alert `json:"alerts"`
		Next   string                `json:"next"`
	}{items, next})
}

func (s *Server) getAlertInbox(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, readAlerts)
	if !ok {
		return
	}
	inbox, err := s.notifications.Inbox(r.Context(), user.OrganizationID)
	if err != nil {
		s.notificationError(w, err)
		return
	}
	if !user.Can("tasks.read") {
		for i := range inbox.Alerts {
			inbox.Alerts[i].JobErrorCode = ""
		}
	}
	writeJSON(w, http.StatusOK, inbox)
}

func (s *Server) getMaintenance(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, readAlerts)
	if !ok {
		return
	}
	items, err := s.notifications.ListMaintenance(r.Context(), user.OrganizationID)
	if err != nil {
		s.notificationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]notifications.Maintenance{"windows": items})
}

func (s *Server) getNotificationChannels(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageNotifications)
	if !ok {
		return
	}
	items, err := s.notifications.ListChannels(r.Context(), user.OrganizationID)
	if err != nil {
		s.notificationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]notifications.Channel{"channels": items})
}

func (s *Server) addMaintenance(w http.ResponseWriter, r *http.Request) {
	s.updateNotification(w, r, manageNotifications, func(user auth.User) (bool, error) {
		var input notifications.MaintenanceInput
		if !decodeBody(w, r, &input, 4096) {
			return false, nil
		}
		return true, s.notifications.AddMaintenance(r.Context(), user, input)
	})
}

func (s *Server) addNotificationChannel(w http.ResponseWriter, r *http.Request) {
	s.updateNotification(w, r, manageNotifications, func(user auth.User) (bool, error) {
		var input notifications.ChannelInput
		if !decodeBody(w, r, &input, 12288) {
			return false, nil
		}
		return true, s.notifications.AddChannel(r.Context(), user, input)
	})
}

func (s *Server) updateNotification(w http.ResponseWriter, r *http.Request, permission string, action func(auth.User) (bool, error)) {
	user, ok := s.authorize(w, r, permission)
	if !ok {
		return
	}
	respond, err := action(user)
	if err != nil {
		s.notificationError(w, err)
	} else if respond {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) notificationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, notifications.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid_notification_settings", "Check the alert view, maintenance period or channel settings.")
	case errors.Is(err, notifications.ErrMissing):
		writeError(w, http.StatusNotFound, "notification_not_found", "The notification entry was not found.")
	case errors.Is(err, notifications.ErrNameUsed):
		writeError(w, http.StatusConflict, "notification_name_in_use", "A notification channel already uses this name.")
	default:
		s.internalError(w, "notification operation", err)
	}
}

func (s *Server) registerNotifications(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/alerts", s.getAlerts)
	mux.HandleFunc("GET /api/v1/alerts/inbox", s.getAlertInbox)
	mux.HandleFunc("GET /api/v1/alerts/maintenance", s.getMaintenance)
	mux.HandleFunc("POST /api/v1/alerts/maintenance", s.addMaintenance)
	mux.HandleFunc("GET /api/v1/alerts/channels", s.getNotificationChannels)
	mux.HandleFunc("POST /api/v1/alerts/channels", s.addNotificationChannel)
	mux.HandleFunc("POST /api/v1/alerts/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		s.updateNotification(w, r, ackAlerts, func(user auth.User) (bool, error) {
			return true, s.notifications.Acknowledge(r.Context(), user, r.PathValue("id"))
		})
	})
	mux.HandleFunc("POST /api/v1/alerts/maintenance/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		s.updateNotification(w, r, manageNotifications, func(user auth.User) (bool, error) {
			return true, s.notifications.CancelMaintenance(r.Context(), user, r.PathValue("id"))
		})
	})
	mux.HandleFunc("POST /api/v1/alerts/channels/{id}/disable", func(w http.ResponseWriter, r *http.Request) {
		s.updateNotification(w, r, manageNotifications, func(user auth.User) (bool, error) {
			return true, s.notifications.DisableChannel(r.Context(), user, r.PathValue("id"))
		})
	})
}
