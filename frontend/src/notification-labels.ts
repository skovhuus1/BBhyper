import type { Translate } from "./i18n";

const alertKinds: Record<string, [string, string]> = {
  "node.install-failed": ["BMC kunne ikke starte installationen", "BMC installer launch failed"],
  "node.install-unconfirmed": ["Kontrollér om BMC startede installationen", "Check whether the BMC launched the installer"],
  "quorum.unavailable": ["Værten kan ikke bekræfte quorum", "Host cannot confirm quorum"],
  "update.available": ["Ny signeret version tilgængelig", "New signed version available"],
  "host.certificate-expiry": ["Værtsagentens certifikat udløber snart", "Host agent certificate expiring"],
  "replication.local-delayed": ["Lokal replikering er forsinket", "Local replication delayed"],
  "replication.peer-delayed": ["Replikering mellem værter er forsinket", "Peer replication delayed"],
  "host.thermal-fault": ["Fejl på temperatursensor", "Temperature sensor fault"],
  "host.thermal-alarm": ["Temperaturalarm", "Temperature alarm"],
  "host.temperature": ["Høj CPU-temperatur", "High CPU temperature"],
  "host.fan": ["Blæseralarm", "Fan alarm"],
  "host.power-sensor": ["Alarm fra strømsensor", "Power sensor alarm"],
  "disk.enclosure": ["Fejl på diskplads i kabinet", "Drive bay fault"],
  "host.supply-missing": ["Strømforsyning mangler", "Power supply absent"],
  "host.supply-health": ["Fejl i strømforsyning", "Power supply fault"],
  "host.mains": ["Netstrøm afbrudt", "Mains power lost"],
  "host.ecc-corrected": ["Rettede ECC-fejl registreret", "Corrected ECC errors recorded"],
  "host.ecc-uncorrected": ["Urettede ECC-fejl registreret", "Uncorrected ECC errors recorded"],
  "raid.degraded": ["RAID mangler diske", "RAID degraded"],
  "disk.failed": ["Fejl på RAID-medlem", "RAID member failure"],
  "disk.smart": ["SMART-advarsel", "SMART warning"],
  "storage.pool-fault": ["Fejl i ZFS-pulje", "ZFS pool fault"],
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
    case "backup.create": return t("VM-backup", "VM backup");
    case "backup.verify": return t("Kontrol af backup", "Backup verification");
    case "backup.copy": return t("Kopiering af backup", "Backup copy");
    case "backup.restore": return t("Gendannelse af VM", "VM restore");
    case "backup.restore-disk": return t("Gendannelse af disk", "Disk restore");
    case "backup.retention": return t("Backupbevaring", "Backup retention");
    case "backup.check": return t("Gendannelsestest", "Restore check");
    case "vm.storage.replicate": return t("Lokal replikering", "Local replication");
    case "vm.storage.replicate-peer": return t("Replikering mellem værter", "Replication between hosts");
    case "vm.export": return t("Eksport af VM", "VM export");
    case "vm.import": return t("Import af VM", "VM import");
    case "vm.storage.move": return t("Flytning af VM-lager", "VM storage move");
    case "iso.delete": return t("Sletning af ISO", "ISO deletion");
    case "update.download": return t("Hentning af opdatering", "Update download");
    case "update.deliver": return t("Overførsel af opdatering", "Update delivery");
    case "update.plan": return t("Opdateringsplan", "Update plan");
    case "update.prepare": return t("Klargøring af opdatering", "Update preparation");
    case "update.boot": return t("Opstart med opdatering", "Update boot");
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
