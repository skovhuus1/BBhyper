package jobs

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

type namespaceDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// The namespace key includes the host: a connected repository ID can occur on
// more than one agent. Never treat a scope as an organization-wide permission.
func NamespaceAccess(ctx context.Context, db namespaceDB, user auth.User, host, repo string, retention bool) (bool, error) {
	if !agent.ValidID(host) || !backup.ValidID(repo) {
		return false, nil
	}
	var level string
	err := db.QueryRow(ctx, `SELECT n.access_level FROM backup_namespace_members n
 JOIN users u ON u.id=n.user_id AND u.organization_id=n.organization_id AND u.disabled_at IS NULL
 JOIN host_connections h ON h.id=n.host_id AND h.organization_id=n.organization_id
 WHERE n.organization_id=$1 AND n.user_id=$2 AND n.host_id=$3 AND n.repository_id=$4 FOR SHARE OF n`,
		user.OrganizationID, user.ID, host, repo).Scan(&level)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && (!retention || level == "retention"), err
}

func scheduledRetentionAllowed(ctx context.Context, db namespaceDB, user auth.User, host, repo string) (bool, error) {
	ok, err := organizationPermission(ctx, db, user.OrganizationID, user.ID, RetainBackupsPermission)
	if err != nil || ok {
		return ok, err
	}
	return NamespaceAccess(ctx, db, user, host, repo, true)
}
func requireRetentionAccess(ctx context.Context, tx pgx.Tx, user auth.User, host, repo string) error {
	if user.Can(RetainBackupsPermission) {
		return nil
	}
	ok, err := NamespaceAccess(ctx, tx, user, host, repo, true)
	if err != nil {
		return err
	}
	if !ok {
		return agent.VMError{Code: "backup_retention_permission"}
	}
	return nil
}
