//go:build linux

package compute

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"virtualization-platform/backend/secrets"
)

const nativeManagementDatabase = "bbhyper"

func recoveryPSQL(ctx context.Context, user, database, sql string) (string, error) {
	command := exec.CommandContext(ctx, "/usr/sbin/runuser", "-u", user, "--", "/usr/bin/psql",
		"-X", "-w", "-qAt", "-h", "/var/run/postgresql", "-v", "ON_ERROR_STOP=1", "-d", database)
	command.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	command.Stdin = strings.NewReader(sql)
	output, err := command.Output()
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			return "", fmt.Errorf("management recovery PostgreSQL command: %w: %s", err, bytes.TrimSpace(failure.Stderr))
		}
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

func recoveryDatabaseExists(ctx context.Context, name string) (bool, error) {
	query := fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname='%s')", name)
	output, err := recoveryPSQL(ctx, "postgres", "postgres", query)
	return output == "t", err
}

func managementDatabaseHasUsersTable(ctx context.Context, user, database string) (bool, error) {
	output, err := recoveryPSQL(ctx, user, database, "SELECT to_regclass('public.users') IS NOT NULL")
	return output == "t", err
}

func verifyFreshManagementDatabase(ctx context.Context) error {
	owner, err := recoveryPSQL(ctx, "postgres", "postgres",
		"SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname='bbhyper'")
	if err != nil {
		return err
	}
	if owner != "bbhyper" {
		return errors.New("the fresh native management database is missing or has a different owner")
	}
	hasTable, err := managementDatabaseHasUsersTable(ctx, "postgres", nativeManagementDatabase)
	if err != nil || !hasTable {
		return err
	}
	empty, err := recoveryPSQL(ctx, "postgres", nativeManagementDatabase, "SELECT NOT EXISTS(SELECT 1 FROM public.users)")
	if err != nil {
		return err
	}
	if empty != "t" {
		return errors.New("management recovery requires a fresh installation without registered users")
	}
	return nil
}

func replaceManagementDatabase(ctx context.Context, plan managementRecoveryPlan, source managementRecoverySource) error {
	originalExists, err := recoveryDatabaseExists(ctx, plan.Original)
	if err != nil {
		return err
	}
	candidateExists, err := recoveryDatabaseExists(ctx, plan.Candidate)
	if err != nil {
		return err
	}
	if originalExists {
		if candidateExists {
			return errors.New("the management recovery database names have an unexpected state")
		}
		// The catalog swap is atomic. If it already happened, verify the live
		// database before completing credential publication.
		return verifyRecoveredManagementDatabase(ctx, nativeManagementDatabase, plan.SourceNode, source)
	}
	if err := verifyFreshManagementDatabase(ctx); err != nil {
		return err
	}
	if !candidateExists {
		query := fmt.Sprintf("CREATE DATABASE %s OWNER bbhyper TEMPLATE template0", plan.Candidate)
		if _, err := recoveryPSQL(ctx, "postgres", "postgres", query); err != nil {
			return err
		}
	}
	restored, err := managementDatabaseHasUsersTable(ctx, "bbhyper", plan.Candidate)
	if err != nil {
		return err
	}
	if !restored {
		if err := restoreManagementDump(ctx, plan.Candidate, source.dump); err != nil {
			return err
		}
	}
	if err := verifyRecoveredManagementDatabase(ctx, plan.Candidate, plan.SourceNode, source); err != nil {
		return err
	}
	if _, err := recoveryPSQL(ctx, "bbhyper", plan.Candidate, holdRestoredManagementActions); err != nil {
		return err
	}
	query := fmt.Sprintf("BEGIN; ALTER DATABASE bbhyper RENAME TO %s; ALTER DATABASE %s RENAME TO bbhyper; COMMIT;",
		plan.Original, plan.Candidate)
	_, err = recoveryPSQL(ctx, "postgres", "postgres", query)
	return err
}

func restoreManagementDump(ctx context.Context, database, dump string) error {
	file, err := os.Open(dump)
	if err != nil {
		return err
	}
	defer file.Close()
	command := exec.CommandContext(ctx, "/usr/sbin/runuser", "-u", "bbhyper", "--", "/usr/bin/pg_restore",
		"--no-password", "--no-owner", "--no-acl", "--exit-on-error", "--single-transaction", "--host=/var/run/postgresql", "--dbname", database)
	command.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	command.Stdin = file
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("restore archived management database: %w: %s", err, bytes.TrimSpace(output))
	}
	return nil
}

func verifyRecoveredManagementDatabase(ctx context.Context, database, node string, source managementRecoverySource) error {
	if !ValidID(node) {
		return errors.New("invalid archived management node identity")
	}
	active, err := recoveryPSQL(ctx, "bbhyper", database, `SELECT EXISTS(
		SELECT 1 FROM public.users u JOIN public.role_assignments a ON a.user_id=u.id
		WHERE u.disabled_at IS NULL AND a.role_id='super-admin' AND a.scope_kind='organization' AND a.scope_id=u.organization_id)`)
	if err != nil {
		return err
	}
	if active != "t" {
		return errors.New("the archive has no active management superadministrator")
	}
	query := fmt.Sprintf(`SELECT json_build_object('id',h.id,'ciphertext',encode(c.ciphertext,'hex'))::text
	FROM public.host_connections h JOIN public.host_credentials c ON c.host_id=h.id
	WHERE h.agent_id='%s' AND h.endpoint='https://127.0.0.1:9450'`, node)
	data, err := recoveryPSQL(ctx, "bbhyper", database, query)
	if err != nil {
		return err
	}
	var row struct {
		ID         string `json:"id"`
		Ciphertext string `json:"ciphertext"`
	}
	if json.Unmarshal([]byte(data), &row) != nil || !ValidID(row.ID) {
		return errors.New("the archived database does not identify this source as its native management host")
	}
	return verifyArchivedLocalHostSecret(row.ID, row.Ciphertext, source)
}

func verifyArchivedLocalHostSecret(hostID, encrypted string, source managementRecoverySource) error {
	key, err := source.masterKey()
	if err != nil {
		return err
	}
	defer clear(key)
	vault, err := secrets.New(key)
	if err != nil {
		return err
	}
	ciphertext, err := hex.DecodeString(encrypted)
	if err != nil {
		return errors.New("the archived native host credential is invalid")
	}
	plain, err := vault.Open("host:"+hostID, ciphertext)
	if err != nil {
		return fmt.Errorf("verify the archived management key against its local host credential: %w", err)
	}
	defer clear(plain)
	var identity struct {
		Token string `json:"token"`
		TLS   string `json:"tlsCertificate"`
	}
	if json.Unmarshal(plain, &identity) != nil ||
		strings.TrimSpace(identity.Token) != string(bytes.TrimSpace(source.files[recoveryAgentToken])) ||
		strings.TrimSpace(identity.TLS) != string(bytes.TrimSpace(source.files[recoveryAgentCert])) {
		return errors.New("the archived local host credential does not match the saved token and certificate")
	}
	return nil
}

// Preserve historical actions and policy definitions while requiring review
// before restoring timers, hardware work or a previously interrupted operation.
const holdRestoredManagementActions = `
BEGIN;
DELETE FROM public.sessions;
WITH held AS (
  UPDATE public.jobs SET status='recovery_required', error_code='management_recovered',
    finished_at=clock_timestamp(), lease_token=NULL, lease_until=NULL
  WHERE status IN ('queued','running','retrying') RETURNING id
)
INSERT INTO public.job_events (job_id,status,detail)
SELECT id,'recovery_required','management_recovered' FROM held;
WITH retained AS (
  UPDATE public.iso_cleanup_candidates SET disposition='retained' WHERE disposition='pending' RETURNING job_id
)
INSERT INTO public.job_events (job_id,status,detail)
SELECT job_id,'iso_cache_retained','management_recovered' FROM retained;
DO $recovery$
BEGIN
  IF to_regclass('public.backup_plans') IS NOT NULL THEN
    UPDATE public.backup_plans SET enabled=false,revision=gen_random_uuid(),last_outcome='management_recovered' WHERE enabled;
    UPDATE public.backup_plan_runs SET status='failed',failure='management_recovered' WHERE status='running';
  END IF;
  IF to_regclass('public.backup_check_schedules') IS NOT NULL THEN
    UPDATE public.backup_check_schedules SET enabled=false,revision=gen_random_uuid(),last_outcome='management_recovered',
      lease_token=NULL,lease_until=NULL WHERE enabled OR lease_token IS NOT NULL;
  END IF;
  IF to_regclass('public.filesystem_snapshot_plans') IS NOT NULL THEN
    UPDATE public.filesystem_snapshot_plans SET enabled=false,revision=gen_random_uuid(),last_outcome='management_recovered' WHERE enabled;
  END IF;
  IF to_regclass('public.backup_retention_policies') IS NOT NULL THEN
    UPDATE public.backup_retention_policies SET enabled=false,revision=gen_random_uuid(),last_outcome='management_recovered',
      lease_token=NULL,lease_until=NULL WHERE enabled OR lease_token IS NOT NULL;
    UPDATE public.backup_retention_policy_runs SET status='failed',failure='management_recovered',finished_at=clock_timestamp()
      WHERE status IN ('running','recovery_required');
  END IF;
  IF EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='vm_storage_policies'
    AND column_name='balancing_actor') THEN
    UPDATE public.vm_storage_policies SET balancing_actor=NULL WHERE balancing_actor IS NOT NULL;
  END IF;
  IF to_regclass('public.bmc_installer_launches') IS NOT NULL THEN
    UPDATE public.bmc_installer_launches SET status=CASE WHEN power_requested_at IS NULL THEN 'failed' ELSE 'needs_check' END,
      reason='management_recovered',credentials=NULL,lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
      WHERE status IN ('queued','running');
  END IF;
  IF to_regclass('public.node_bootstrap_pending_enrollments') IS NOT NULL THEN
    DELETE FROM public.node_bootstrap_pending_enrollments;
  END IF;
  IF to_regclass('public.notification_deliveries') IS NOT NULL THEN
    UPDATE public.notification_deliveries SET status='skipped',lease_id=NULL,lease_until=NULL,
      finished_at=clock_timestamp() WHERE status IN ('queued','running','retrying');
  END IF;
END
$recovery$;
COMMIT;
`
