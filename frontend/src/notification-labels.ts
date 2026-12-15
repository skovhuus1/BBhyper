import type { Translate } from "./i18n";

const alertKinds: Record<string, [string, string]> = {
  "host.unreachable": ["Vært utilgængelig", "Host unreachable"],
  "host.cpu-high": ["Høj CPU-belastning", "High CPU usage"],
  "host.memory-pressure": ["Vedvarende hukommelsespres", "Sustained memory pressure"],
  "vm.crashed": ["Virtuel maskine stoppet uventet", "Virtual machine stopped unexpectedly"],
  "storage.unavailable": ["Lager utilgængeligt", "Storage unavailable"],
  "storage.capacity": ["Lav ledig lagerplads", "Low storage space"],
  "job.failed": ["Job fejlet", "Job failed"],
  "ha.failover.completed": ["HA-overtagelse gennemført", "HA failover completed"],
  "ha.failover.guest-responsive": ["Gæsteagent svarede efter HA-overtagelse", "Guest agent responded after HA failover"],
  "ha.failover.guest-timeout": ["Gæsteagent svarede ikke efter HA-overtagelse", "Guest agent timed out after HA failover"],
  "ha.failover.guest-interrupted": ["Gæstetjek afbrudt efter HA-overtagelse", "Guest check interrupted after HA failover"],
};

type AlertInfo = { kind: string; severity: string; source: string };

export function alertTitle({ kind, severity }: AlertInfo, t: Translate) {
  // record_job_alert assigns critical only to recovery_required jobs.
  if (kind === "job.failed" && severity === "critical") {
    return t("Opgaven kræver kontrol", "Job requires review");
  }
  const label = alertKinds[kind];
  return label ? t(...label) : kind;
}

export function alertSource({ kind, source }: AlertInfo, t: Translate) {
  if (kind !== "job.failed") return source;
  switch (source) {
    case "storage.local.change": return t("Ændring af lokalt lager", "Local datastore change");
    case "storage.zfs.pool.create": return t("Oprettelse af ZFS-pulje", "ZFS pool creation");
    default: return source;
  }
}

export function alertSeverity(severity: string, t: Translate) {
  if (severity === "critical") return { state: "unreachable", label: t("Kritisk", "Critical") };
  if (severity === "warning") return { state: "suspended", label: t("Advarsel", "Warning") };
  return { state: "unknown", label: t("Info", "Info") };
}
