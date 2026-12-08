package api

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"virtualization-platform/backend/auth"
)

const auditPageSize = 50

type auditEntry struct {
	ID         string    `json:"id"`
	ActorID    string    `json:"actorId"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	SubjectID  *string   `json:"subjectId,omitempty"`
	Subject    *string   `json:"subject,omitempty"`
	Result     string    `json:"result"`
	OccurredAt time.Time `json:"occurredAt"`
}

type auditPage struct {
	Entries []auditEntry `json:"entries"`
	Next    string       `json:"next,omitempty"`
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "audit.read")
	if !ok {
		return
	}
	query := r.URL.Query()
	search := strings.TrimSpace(query.Get("search"))
	result := query.Get("result")
	var before pgtype.UUID
	invalidCursor := false
	if raw := query.Get("before"); raw != "" {
		invalidCursor = before.Scan(raw) != nil || !before.Valid
	}
	validResult := result == "" || result == "success" || result == "denied" || result == "failed" ||
		result == "queued" || result == "requested" || result == "recorded"
	if invalidCursor || !validResult || len(search) > 256 || !utf8.ValidString(search) || strings.ContainsRune(search, 0) {
		writeError(w, http.StatusBadRequest, "invalid_audit_filter", "The audit filter is invalid.")
		return
	}

	rows, err := s.db.Query(r.Context(), `SELECT a.id::text, actor.id::text,
		COALESCE(NULLIF(actor.username,''),actor.email), a.action, a.subject_id::text,
		COALESCE(NULLIF(subject.username,''),subject.email), outcome.result, a.occurred_at
		FROM audit_logs a
		JOIN users actor ON actor.id=a.actor_id AND actor.organization_id=a.organization_id
		LEFT JOIN users subject ON subject.id=a.subject_id AND subject.organization_id=a.organization_id
			AND a.action LIKE 'auth.user.%'
		CROSS JOIN LATERAL (VALUES (CASE
			WHEN a.result IN ('success','confirmed','applied','verified') THEN 'success'
			WHEN a.result IN ('denied','rejected') THEN 'denied'
			WHEN a.result IN ('failed','error') THEN 'failed'
			WHEN a.result='queued' THEN 'queued'
			WHEN a.result='requested' THEN 'requested'
			ELSE 'recorded'
		END)) outcome(result)
		WHERE a.organization_id=$1
			AND ($2::uuid IS NULL OR (a.occurred_at,a.id) < (
				SELECT cursor.occurred_at,cursor.id FROM audit_logs cursor
				WHERE cursor.organization_id=$1 AND cursor.id=$2
			))
			AND ($3='' OR outcome.result=$3)
			AND ($4='' OR strpos(lower(concat_ws(' ',COALESCE(NULLIF(actor.username,''),actor.email),actor.id,a.action,
				COALESCE(NULLIF(subject.username,''),subject.email),a.subject_id)),lower($4))>0)
		ORDER BY a.occurred_at DESC,a.id DESC LIMIT $5`, actor.OrganizationID, before, result, search, auditPageSize+1)
	if err != nil {
		s.internalError(w, "read audit records", err)
		return
	}
	defer rows.Close()
	page := auditPage{Entries: make([]auditEntry, 0, auditPageSize+1)}
	for rows.Next() {
		var entry auditEntry
		if err := rows.Scan(&entry.ID, &entry.ActorID, &entry.Actor, &entry.Action, &entry.SubjectID,
			&entry.Subject, &entry.Result, &entry.OccurredAt); err != nil {
			s.internalError(w, "read audit record", err)
			return
		}
		page.Entries = append(page.Entries, entry)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, "read audit records", err)
		return
	}
	if len(page.Entries) > auditPageSize {
		page.Entries = page.Entries[:auditPageSize]
		page.Next = page.Entries[auditPageSize-1].ID
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) recordAuditAttempt(ctx context.Context, actor auth.User, action, subjectID, result string) {
	var subject pgtype.UUID
	_ = subject.Scan(subjectID)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := s.db.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,$5)`, actor.OrganizationID, actor.ID, subject, action, result); err != nil {
		s.log.Error("could not save audit record", "action", action, "result", result)
	}
}
