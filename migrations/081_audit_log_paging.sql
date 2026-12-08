CREATE INDEX audit_logs_org_time_id_index ON audit_logs (organization_id, occurred_at DESC, id DESC);
