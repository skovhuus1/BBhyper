import { useEffect, useState } from "react";
import { api, type LiveMigrationDestination, type LiveMigrationDestinationView } from "./api";
import { errorText, type Translate } from "./i18n";

const reasons: Record<string, [string, string]> = {
  source_unreachable: ["Kildeværtens VM-status er utilgængelig.", "The source host’s VM status is unavailable."],
  vm_not_running: ["VM’en skal køre for at se flyttemål.", "The VM must be running to view migration destinations."],
  vm_definition_unavailable: ["VM-konfigurationen kunne ikke læses.", "The VM configuration could not be read."],
  quorum_unconfigured: ["Quorumadgang til liveflytning mangler.", "Quorum access for live migration has not been configured."],
  quorum_unavailable: ["Quorum kunne ikke bekræfte værterne.", "Quorum could not confirm the hosts."],
  vm_ownership_unregistered: ["VM’en har endnu ingen ejer i quorum.", "The VM has no owner registered in quorum."],
  vm_owner_changed: ["Quorum registrerer en anden vært som ejer.", "Quorum records a different host as the owner."],
  vm_handoff_pending: ["En overdragelse af VM’en er allerede reserveret.", "A handoff is already reserved for this VM."],
  source_boot_unconfirmed: ["Kildeværtens aktuelle opstart er ubekræftet.", "The source host’s current boot is unconfirmed."],
  host_unreachable: ["Værten kan ikke kontaktes", "Host unreachable"],
  compute_unavailable: ["KVM eller QEMU er utilgængelig", "KVM or QEMU unavailable"],
  host_boot_unconfirmed: ["Opstart ubekræftet i klyngen", "Boot unconfirmed in this cluster"],
  cluster_confirmed: ["Opstart bekræftet i klyngen", "Boot confirmed in this cluster"],
  storage_network_confirmed: ["Systemdisken og VM’ens portgrupper er bekræftet.", "The system disk and the VM’s port groups are confirmed."],
  source_inspection_unavailable: ["Kildeværten kunne ikke kontrollere den kørende VM.", "The source host could not inspect the running VM."],
  destination_inspection_unavailable: ["Destinationsværten kunne ikke udføre kontrollen.", "The destination host could not complete the check."],
  inspection_disk_unavailable: ["Den oprindelige OpenZFS-systemdisk kunne ikke verificeres.", "The original OpenZFS system disk could not be verified."],
  inspection_guest_network_unavailable: ["En af VM’ens portgrupper mangler eller er ændret.", "One of the VM’s port groups is missing or has changed."],
  inspection_unsupported_vm: ["Installationsmediet eller firmwareindstillingerne forhindrer liveflytning.", "The installation media or firmware settings prevent live migration."],
  inspection_definition_conflict: ["Destinationsværten har en anden konfiguration for samme VM.", "The destination host has a different configuration for this VM."],
  inspection_destination_busy: ["Destinationsværten har allerede lokal tilstand for denne VM.", "The destination host already has local state for this VM."],
  inspection_ownership_changed: ["VM’ens ejerskab eller en værts opstart er ændret. Opdatér status.", "The VM ownership or a host boot changed. Refresh the status."],
  inspection_source_not_ready: ["Kildeværten kunne ikke bekræfte den kørende VM.", "The source host could not confirm the running VM."],
};

export function VMMigrationDestinations({ host, vm, t }: { host: string; vm: string; t: Translate }) {
  const [revision, setRevision] = useState(0);
  const [report, setReport] = useState<LiveMigrationDestinationView>();
  const [failure, setFailure] = useState<unknown>(null);
  const [selected, setSelected] = useState<{ id: string; name: string }>();
  const [inspection, setInspection] = useState<LiveMigrationDestination>();
  const [inspectionFailure, setInspectionFailure] = useState<unknown>(null);
  const path = "/hosts/" + encodeURIComponent(host) + "/vms/" + encodeURIComponent(vm) + "/live-migration-destinations";

  useEffect(() => {
    const request = new AbortController();
    api<LiveMigrationDestinationView>(path, "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setReport(result); })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [path, revision]);

  useEffect(() => {
    if (!selected) return;
    const request = new AbortController();
    api<LiveMigrationDestination>(path + "/" + encodeURIComponent(selected.id), "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setInspection(result); })
      .catch(error => { if (!request.signal.aborted) setInspectionFailure(error); });
    return () => request.abort();
  }, [path, selected]);

  function refresh() {
    setReport(undefined);
    setFailure(null);
    setSelected(undefined);
    setInspection(undefined);
    setInspectionFailure(null);
    setRevision(value => value + 1);
  }

  const reason = (status: string) => t(...(reasons[status] ?? ["Status ukendt", "Unknown status"]));
  const loading = !report && failure === null;
  return <>
    {loading && <p role="status" className="muted">{t("Tjekker værterne i klyngen…", "Checking the hosts in quorum…")}</p>}
    {failure !== null && <p role="alert" className="error">{errorText(failure, t)}</p>}
    {report?.sourceIssue && <p role="status">{reason(report.sourceIssue)}</p>}
    {report && !report.sourceIssue && (report.destinations.length ? <>
      <p className="field-note">{t("Kontrollér en vært for at bekræfte VM’ens systemdisk og portgrupper. CPU og migrationsforbindelse kræver særskilt kontrol.",
        "Check a host to verify the VM’s disk and port groups. The CPU and migration connection require separate checks.")}</p>
      <dl className="properties">
        {report.destinations.map(host => <div key={host.id} className="vm-migration-host">
          <dt>{host.name}</dt>
          <dd><div className="vm-migration-host-actions">
            <span className="status" data-state={host.status === "cluster_confirmed" ? "online" : "unknown"}>
              <i aria-hidden="true" />{reason(host.status)}
            </span>
            {host.status === "cluster_confirmed" && <button className="secondary" type="button"
              aria-label={t("Kontrollér", "Check") + " " + host.name}
              disabled={selected?.id === host.id && !inspection && inspectionFailure === null}
              onClick={() => {
                setInspection(undefined);
                setInspectionFailure(null);
                setSelected({ id: host.id, name: host.name });
              }}>{t("Kontrollér", "Check")}</button>}
          </div></dd>
        </div>)}
      </dl>
    </> : <p>{t("Der er ingen andre registrerede værter.", "There are no other registered hosts.")}</p>)}
    {selected && <div role={inspectionFailure === null ? "status" : "alert"} className="vm-migration-inspection">
      <strong>{selected.name}</strong>
      <span>{inspectionFailure !== null ? errorText(inspectionFailure, t) :
        inspection ? reason(inspection.status) : t("Kontrollerer VM’en på de to værter…", "Checking the VM on both hosts…")}</span>
    </div>}
    <div><button type="button" className="secondary" disabled={loading} onClick={refresh}>{t("Opdatér status", "Refresh status")}</button></div>
  </>;
}
