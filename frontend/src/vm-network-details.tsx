import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { api, RequestError, type Host, type Resource, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";
import { useVMGuestAgent, vmNetworkAddresses } from "./vm-guest-agent";
import { VMNetworkPolicy } from "./vm-network-policy";
import { nicModelLabel } from "./vm-nic-model";
import { VMAdditionalNetworkForm } from "./vm-additional-network";
import { portGroupLabel } from "./vms";

const maxAdditionalSlot = 15;
const activeJobStatuses = ["queued", "running", "retrying"];

export function VMNetworkDetails({ vm, host, network, portGroup, t, editConnection, rateCSRF, onQueued, editCSRF, jobID, openJob, onSettled, openSettings }: {
  vm: Resource; host?: Host; network: string; portGroup?: NonNullable<Host["capabilities"]["portGroups"]>[number]; t: Translate;
  editConnection?: ReactNode; rateCSRF?: string; editCSRF?: string; onQueued: (id: string) => void;
  jobID?: string; openJob?: (id: string) => void; onSettled: () => void;
  openSettings: () => void;
}) {
  const { report, state: agentState, status: agentStatus } = useVMGuestAgent(vm, host, t);
  const [editor, setEditor] = useState<{ kind: "rate" | "policy"; slot: number }>();
  const editorID = useId();
  const opener = useRef<HTMLButtonElement>(null);
  const connected = vm.networkVlan != null && vm.networkVlan > 0;
  const additional = vm.additionalNetworkAdapters ?? [];
  const hasAdapters = connected || additional.length > 0;
  const [adapterForm, setAdapterForm] = useState<{ slot: number; live: boolean }>();
  const adapterSlot = adapterForm?.slot;
  const adapterFormID = useId();
  const adapterOpener = useRef<HTMLButtonElement>(null);
  const selectedAdapter = additional.find(adapter => adapter.slot === adapterSlot);
  const nextSlot = Array.from({ length: maxAdditionalSlot }, (_, index) => index + 1)
    .find(slot => !additional.some(adapter => adapter.slot === slot));
  const reachable = !vm.stale && host?.status === "reachable";
  const live = reachable && vm.status === "running" && !vm.paused;
  const ip = vmNetworkAddresses(vm, host, report);
  const assignedIPs = new Set([ip.primary, ...ip.additional].flatMap(adapter => adapter.addresses)
    .map(address => address.split("/")[0]));
  const otherAddresses = report?.addresses?.filter(address => !assignedIPs.has(address.split("/")[0])) ?? [];
  const linkStatus = (linkUp: boolean | undefined) => !reachable ? ["unknown", t("Ukendt", "Unknown")] :
    vm.status === "stopped" ? ["stopped", t("Stoppet", "Stopped")] :
    vm.status === "failed" ? ["unavailable", t("VM-fejl", "VM failed")] :
    vm.paused ? ["paused", t("Pause", "Paused")] :
    linkUp === true ? ["online", t("Forbindelse oppe", "Link up")] :
    linkUp === false ? ["offline", t("Forbindelse nede", "Link down")] : ["configured", t("Konfigureret", "Configured")];
  const addressMessages: Partial<Record<typeof agentState, string>> = {
    checking: t("Henter IP-adresser…", "Checking IP addresses…"),
    inactive: t("Vises, når VM’en kører", "Shown while the VM is running"),
    paused: t("Vises, når VM’en fortsætter", "Shown when the VM resumes"),
  };
  function addressCell(values: string[], guestReported: boolean) {
    if (values.length > 0) return <>
      <AddressList addresses={values} />
      {!guestReported && <small>{t("Observeret på værten", "Observed by host")}</small>}
    </>;
    const message = guestReported ? t("Ingen IP rapporteret for dette netkort", "No IP reported for this adapter") :
      addressMessages[agentState] ?? (live && host?.capabilities.vmObservedNetworkAddresses ?
        t("Afventer observeret IP-adresse", "Waiting for an observed IP address") :
        t("IP-adresser utilgængelige", "IP addresses unavailable"));
    return <span className="muted">{message}</span>;
  }
  const agentLabel = t("Gæsteagent", "Guest agent");
  const rateSupported = !!host?.capabilities.vmNetworkRate;
  const policySupported = !!host?.capabilities.vmGuestPolicy;
  const rateMutable = reachable && !!vm.configurationRevision && vm.status === "stopped";
  const policyMutable = reachable && !!vm.configurationRevision && (vm.status === "stopped" || vm.status === "failed");
  const adapterSettings = [
    ...(connected ? [{ slot: 0, vlan: vm.networkVlan, mtu: vm.networkMtu, egressKBps: vm.networkEgressKBps,
      policy: vm.guestPolicy, policyActive: vm.guestPolicyActive }] : []),
    ...additional,
  ];
  const editedSettings = editor && adapterSettings.find(adapter => adapter.slot === editor.slot);
  const labels = {
    device: t("Enhed", "Device"), network: t("Netværk", "Network"),
    mac: t("MAC-adresse", "MAC address"), addresses: t("IP-adresser", "IP addresses"), status: t("Status", "Status"),
  };
  const unavailable = t("Utilgængelig", "Unavailable");
  const editBlocked = !reachable ? t("Værten skal kunne kontaktes", "The host must be reachable") :
    !vm.configurationRevision ? t("VM-konfigurationen er utilgængelig", "The VM configuration is unavailable") :
      t("VM’en skal være stoppet", "The VM must be stopped");
  const canEditAdditional = Boolean(editCSRF && host?.capabilities.vmMultipleNetworkAdapters);
  const canChooseGroup = host?.capabilities.portGroups?.some(group => group.generation);
  const canManageHotplug = Boolean(editCSRF && host?.capabilities.vmNetworkHotplug);
  const runningHotplug = canManageHotplug && vm.networkHotplug && reachable && !!vm.configurationRevision &&
    vm.status === "running" && !vm.paused;
  const firstConnectedSlot = connected ? 0 : additional.find(adapter => adapter.vlan)?.slot;
  const addSlot = runningHotplug
    ? firstConnectedSlot === undefined ? 0 : Array.from({ length: maxAdditionalSlot }, (_, index) => index + 1)
      .find(slot => (!vm.bootOrder || slot > firstConnectedSlot) && !additional.some(adapter => adapter.slot === slot))
    : canEditAdditional && rateMutable && hasAdapters ? nextSlot : undefined;
  const [jobStatus, setJobStatus] = useState<{ id: string; status: string; errorCode?: string }>();
  const status = jobStatus?.id === jobID ? jobStatus : undefined;
  const canTrackJob = Boolean(openJob);
  const pending = Boolean(jobID && canTrackJob && (!status || activeJobStatuses.includes(status.status)));

  useEffect(() => {
    if (!jobID || !canTrackJob) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read(id: string) {
      try {
        const job = await api<VMEditJob>("/jobs/" + encodeURIComponent(id), "GET", undefined, undefined, { signal: request.signal });
        if (request.signal.aborted) return;
        if (job.id !== id || !job.status) {
          setJobStatus({ id, status: "unavailable" });
          return;
        }
        setJobStatus({ id, status: job.status, errorCode: job.errorCode });
        if (!activeJobStatuses.includes(job.status)) {
          onSettled();
          return;
        }
      } catch (error) {
        if (request.signal.aborted) return;
        if (error instanceof RequestError && error.status < 500 && ![408, 429].includes(error.status)) {
          setJobStatus({ id, status: "unavailable" });
          return;
        }
        setJobStatus({ id, status: "retrying_status" });
      }
      timer = setTimeout(() => void read(id), 2000);
    }
    void read(jobID);
    return () => { request.abort(); clearTimeout(timer); };
  }, [jobID, canTrackJob, onSettled]);

  const jobMessage = !canTrackJob ? t("Ændringen er sendt. Opgavestatus kræver læseadgang.", "Change submitted. Task status requires read access.") :
    status?.status === "completed" ? t("Netværksændringen er gemt.", "The network change was saved.") :
    status?.status === "recovery_required" ? t("Netværksændringen kræver kontrol.", "The network change needs review.") :
    status?.status === "failed" ? t("Netværksændringen kunne ikke gemmes.", "The network change could not be saved.") :
    status?.status === "canceled" ? t("Netværksændringen er annulleret.", "The network change was canceled.") :
    status?.status === "unavailable" ? t("Netværksopgavens status er utilgængelig.", "The network task status is unavailable.") :
    status?.status === "retrying_status" ? t("Prøver at hente status igen…", "Retrying the status check…") :
    status?.status === "retrying" ? t("Netværksændringen prøves igen.", "Retrying the network change.") :
    status?.status === "running" ? t("Gemmer netværksændringen…", "Saving the network change…") :
    t("Netværksændringen er sat i kø.", "The network change is queued.");

  function closeEditor() {
    setEditor(undefined);
    requestAnimationFrame(() => opener.current?.focus());
  }

  function closeAdapterForm() {
    setAdapterForm(undefined);
    requestAnimationFrame(() => adapterOpener.current?.focus());
  }

  function adapterStatus(linkUp?: boolean) {
    const [state, label] = linkStatus(linkUp);
    return <span className="status" data-state={state}><i aria-hidden="true" />{label}</span>;
  }

  function editButton(slot: number, kind: "rate" | "policy", label: string, editable: boolean, supported: boolean) {
    if (!supported || !rateCSRF) return null;
    const expanded = editor?.kind === kind && editor.slot === slot;
    return <button className="secondary vm-network-edit" type="button" disabled={!editable || Boolean(editedSettings)}
      title={!editable ? editBlocked : undefined} aria-expanded={expanded}
      aria-controls={expanded ? editorID : undefined} onClick={(event) => {
        opener.current = event.currentTarget;
        setEditor({ kind, slot });
      }}>
      {label}
    </button>;
  }

  return <>
    {jobID && <div className="vm-network-job">
      <div role="status">
        <p>{jobMessage}</p>
        {status?.errorCode && <small className="muted">{errorText(new RequestError(409, status.errorCode), t)}</small>}
      </div>
      {openJob && <button className="secondary" type="button" onClick={() => openJob(jobID)}>{t("Se opgave", "View task")}</button>}
    </div>}
    <fieldset className="vm-network-table" aria-labelledby={editorID + "-adapters"} disabled={pending || status?.status === "retrying_status"}>
      <div className="vm-network-header" data-empty={!hasAdapters}>
        <div className="vm-network-summary">
          <h4 id={editorID + "-adapters"}>{t("Virtuelle netkort", "Virtual network adapters")}</h4>
          {!hasAdapters && <p className="muted">{t("Ingen virtuelle netkort er tilsluttet.",
            "No virtual network adapters are attached.")}</p>}
          {hasAdapters && <p className="field-note">{agentLabel} · {agentStatus}{report?.agentVersion && " · " + report.agentVersion}</p>}
          {agentState === "disabled" && host?.capabilities.vmGuestAgent && <button type="button" className="workspace-link" onClick={openSettings}>
            {t("Åbn indstillinger for gæsteagent", "Open guest agent settings")}
          </button>}
        </div>
        <div className="vm-network-header-actions">
          {editConnection ?? <p className="field-note">
            {!host || !reachable ? t("Værten er utilgængelig.", "The host is unreachable.") :
              !host.capabilities.vmEdit ? t("Værten understøtter ikke VM-redigering.", "The host does not support VM editing.") :
                t("Din rolle har læseadgang til netværket.", "Your role has read-only network access.")}
          </p>}
          {addSlot !== undefined && canChooseGroup && <button
            className={runningHotplug || connected ? "primary" : "secondary"} type="button" aria-expanded={adapterSlot === addSlot}
            aria-controls={adapterSlot === addSlot ? adapterFormID : undefined} aria-disabled={adapterSlot !== undefined}
            onClick={event => {
              if (adapterSlot !== undefined) return;
              adapterOpener.current = event.currentTarget;
              setAdapterForm({ slot: addSlot, live: Boolean(runningHotplug) });
            }}>{runningHotplug ? t("Tilslut netkort under drift", "Attach adapter live") : t("Tilføj netkort", "Add adapter")}</button>}
          {canManageHotplug && reachable && vm.status === "running" && !vm.networkHotplug && <p className="field-note">
            {t("Stop VM’en for at klargøre netkort under drift.", "Stop the VM to enable live network attachment.")}
          </p>}
          {runningHotplug && !canChooseGroup && <p className="field-note">
            {t("Værten har ingen portgrupper til nye netkort.", "There are no port groups on this host for new adapters.")}
          </p>}
          {editCSRF && canManageHotplug && !adapterForm && rateMutable && <VMNetworkHotplugControl
            vm={vm} csrf={editCSRF} t={t} onQueued={onQueued} />}
          {canEditAdditional && connected && rateMutable && !canChooseGroup && <p className="field-note">
            {t("Værten har ingen portgrupper til nye netkort.", "There are no port groups on this host for new adapters.")}
          </p>}
        </div>
      </div>
      {adapterForm && host && editCSRF && <VMAdditionalNetworkForm key={adapterForm.slot} id={adapterFormID} vm={vm} host={host}
        adapter={selectedAdapter} slot={adapterForm.slot} live={adapterForm.live}
        csrf={editCSRF} t={t} onQueued={onQueued} onClose={closeAdapterForm} />}
      {hasAdapters && <table role="table" aria-labelledby={editorID + "-adapters"}>
        <thead role="rowgroup"><tr role="row">{Object.values(labels).map(label =>
          <th key={label} scope="col" role="columnheader">{label}</th>)}</tr></thead>
        <tbody role="rowgroup">{connected && <tr role="row">
          <th scope="row" role="rowheader" className="vm-network-device">VIF #0<small>{nicModelLabel(vm.nicModel)}</small></th>
          <NetworkCell label={labels.network}>
            <strong>{portGroup?.internetSharing ? portGroupLabel(portGroup, t) : portGroup?.name ?? network}</strong>
            {portGroup && !portGroup.internetSharing && <small>VLAN {vm.networkVlan}</small>}
            {!portGroup && reachable && !!vm.networkGeneration && <small>{t("Portgruppe utilgængelig", "Port group unavailable")}</small>}
          </NetworkCell>
          <NetworkCell label={labels.mac}><span className="mono">{vm.networkMac ?? "—"}</span></NetworkCell>
          <NetworkCell label={labels.addresses}>
            {addressCell(ip.primary.addresses, ip.primary.reported)}
          </NetworkCell>
          <NetworkCell label={labels.status}>
            {adapterStatus(vm.networkLinkUp)}
          </NetworkCell>
        </tr>}
        {additional.map((adapter, index) => {
          const group = host?.capabilities.portGroups?.find(item => item.vlan === adapter.vlan && item.generation === adapter.generation);
          const { addresses, reported } = ip.additional[index];
          return <tr role="row" key={adapter.slot}>
            <th scope="row" role="rowheader" className="vm-network-device">VIF #{adapter.slot}<small>{nicModelLabel(adapter.model)}</small></th>
            <NetworkCell label={labels.network}>
              {group && <strong>{group.internetSharing ? portGroupLabel(group, t) : group.name}</strong>}
              {!group?.internetSharing && <span>{adapter.vlan ? "VLAN " + adapter.vlan : "—"}</span>}
              {!group && reachable && !!adapter.vlan && <small>{t("Portgruppe utilgængelig", "Port group unavailable")}</small>}
              {reachable && adapter.mtu !== undefined && <small>MTU {adapter.mtu}</small>}
            </NetworkCell>
            <NetworkCell label={labels.mac}><span className="mono">{adapter.macAddress}</span></NetworkCell>
            <NetworkCell label={labels.addresses}>
              {adapter.vlan ? addressCell(addresses, reported) : "—"}
            </NetworkCell>
            <NetworkCell label={labels.status}>
              {adapter.vlan ? adapterStatus(adapter.linkUp) : <span className="status">{t("Frakoblet", "Disconnected")}</span>}
              {canEditAdditional && <button className="secondary vm-network-edit" type="button" disabled={!rateMutable}
                aria-disabled={adapterSlot !== undefined}
                aria-expanded={adapterSlot === adapter.slot} aria-controls={adapterSlot === adapter.slot ? adapterFormID : undefined}
                aria-label={t("Redigér netkort", "Edit adapter") + " VIF #" + adapter.slot}
                title={!rateMutable ? editBlocked : undefined} onClick={event => {
                  if (adapterSlot !== undefined) return;
                  adapterOpener.current = event.currentTarget;
                  setAdapterForm({ slot: adapter.slot, live: false });
                }}>{t("Redigér netkort", "Edit adapter")}</button>}
            </NetworkCell>
          </tr>;
        })}
        </tbody>
      </table>}
      {hasAdapters && <details className="vm-network-advanced">
        <summary>{t("Avancerede netværksindstillinger", "Advanced network settings")}</summary>
        <div className="vm-network-advanced-content">
          {adapterSettings.map(adapter => {
            const allowedIPs = adapter.policy?.allowedIPs ?? [];
            const rules = adapter.policy?.rules ?? [];
            const rateValue = adapter.egressKBps ? adapter.egressKBps.toLocaleString(t("da-DK", "en-GB")) :
              rateSupported ? t("Ubegrænset", "Unlimited") : unavailable;
            return <section className="vm-network-adapter-settings" key={adapter.slot} aria-label={"VIF #" + adapter.slot}>
              {(adapterSettings.length > 1 || adapter.slot !== 0) && <h5>VIF #{adapter.slot}</h5>}
              <dl className="vm-network-advanced-settings">
                {adapter.slot === 0 && vm.networkSwitch && <div>
                  <dt>{t("Virtuel switch", "Virtual switch")}</dt><dd className="mono">{vm.networkSwitch}</dd>
                </div>}
                <div>
                  <dt>{t("Værts-MTU", "Host MTU")}</dt><dd>{reachable && adapter.mtu ? adapter.mtu : "—"}</dd>
                </div>
                <div>
                  <dt>{t("Udgående grænse (kB/s)", "Outbound limit (kB/s)")}</dt>
                  <dd>
                    <span>{rateValue}</span>
                    {editButton(adapter.slot, "rate", t("Redigér grænse", "Edit limit"), rateMutable, rateSupported)}
                  </dd>
                </div>
                <div>
                  <dt>{t("Udgående prioritet", "Outbound priority")}</dt>
                  <dd>{adapter.policy?.priority === "high" ? t("Høj", "High") : adapter.policy?.priority === "low" ? t("Lav", "Low") :
                    host?.capabilities.vmNetworkPriority ? t("Standard", "Default") : unavailable}</dd>
                </div>
                <div>
                  <dt>{t("Tilladte kilde-IP’er", "Allowed source IPs")}</dt>
                  <dd>{allowedIPs.length ? <AddressList addresses={allowedIPs} /> :
                    <span>{policySupported || adapter.policy ? t("Alle", "All") : unavailable}</span>}</dd>
                </div>
                <div>
                  <dt>{t("Trafikregler", "Traffic rules")}</dt>
                  <dd>
                    {rules.length > 0 ? <ol className="vm-network-rule-list">{rules.map((rule, index) => <li key={index}>
                      {rule.direction === "in" ? t("Indgående", "Inbound") : t("Udgående", "Outbound")} ·
                      {" "}{rule.action === "allow" ? t("Tillad", "Allow") : t("Blokér", "Block")} ·
                      {" "}{rule.protocol === "any" ? t("Al IP-trafik", "Any IP traffic") : rule.protocol.toUpperCase()}
                      {rule.port ? " " + rule.port : ""}{rule.peer ? " · " + rule.peer : ""}
                    </li>)}</ol> :
                      <span>{policySupported || adapter.policy ? t("Ingen regler", "No rules") : unavailable}</span>}
                    {!!adapter.policy && <small className="muted">{!adapter.vlan ? t("Anvendes ved tilslutning", "Applies when connected") :
                      reachable && adapter.policyActive === true ? t("Politik aktiv", "Policy active") :
                        policyMutable ? t("Anvendes ved opstart", "Applies on start") : t("Aktivering ubekræftet", "Activation unconfirmed")}</small>}
                    {editButton(adapter.slot, "policy", t("Redigér politik", "Edit policy"), policyMutable, policySupported)}
                  </dd>
                </div>
              </dl>
              {editor?.kind === "rate" && editor.slot === adapter.slot && rateSupported && rateCSRF &&
                <VMOutboundRate id={editorID} vm={vm} slot={adapter.slot} rate={adapter.egressKBps} t={t} csrf={rateCSRF}
                  mutable={rateMutable} onQueued={onQueued} onClose={closeEditor} />}
              {editor?.kind === "policy" && editor.slot === adapter.slot && policySupported && rateCSRF &&
                <VMNetworkPolicy id={editorID} vm={vm} slot={adapter.slot} policy={adapter.policy} t={t} csrf={rateCSRF}
                  prioritySupported={!!host?.capabilities.vmNetworkPriority}
                  mutable={policyMutable} onQueued={onQueued} onClose={closeEditor} />}
            </section>;
          })}
        </div>
      </details>}
    </fieldset>
    {otherAddresses.length > 0 && <dl className="properties">
      <dt>{t("Øvrige rapporterede IP-adresser", "Other reported IP addresses")}</dt>
      <dd><AddressList addresses={otherAddresses} /></dd>
    </dl>}
  </>;
}

function NetworkCell({ label, children }: { label: string; children: ReactNode }) {
  return <td role="cell">
    <span className="vm-network-cell-label" aria-hidden="true">{label}</span>
    <div className="vm-network-cell-value">{children}</div>
  </td>;
}

function AddressList({ addresses }: { addresses: string[] }) {
  return <ul className="vm-network-addresses">{addresses.map(address => <li key={address} className="mono">{address}</li>)}</ul>;
}

type RateRequest = { id: string; revision: string; slot?: number; networkEgressKBps: number };

function VMOutboundRate({ id, vm, slot, rate, csrf, t, mutable, onQueued, onClose }: {
  id: string; vm: Resource; slot: number; rate?: number; csrf: string; t: Translate;
  mutable: boolean; onQueued: (id: string) => void; onClose: () => void;
}) {
  const [revision] = useState(vm.configurationRevision);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [retry, setRetry] = useState<RateRequest>();
  const available = mutable && revision === vm.configurationRevision;

  async function send(input: RateRequest) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>(`/hosts/${vm.hostId}/vms/${vm.externalId}/network-rate`, "PATCH", input, csrf);
      setRetry(undefined);
      onQueued(job.id);
      onClose();
    } catch (error) {
      setFailure(error);
      setRetry(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!available || busy || retry || !revision) return;
    const data = new FormData(event.currentTarget);
    void send({ id: crypto.randomUUID(), revision, slot: slot || undefined, networkEgressKBps: Number(data.get("rate")) });
  }

  return <form id={id} className="vm-network-policy-form vm-network-rate-form" onSubmit={save} aria-labelledby={id + "-title"}>
    <h4 id={id + "-title"}>{t("Udgående grænse for", "Outbound limit for")} VIF #{slot}</h4>
    {!available && <p className="error" role="alert">{t("Værtens forbindelse eller VM’ens tilstand er ændret.",
      "The host connection or VM state has changed.")}</p>}
    <label>{t("Udgående grænse (kB/s)", "Outbound limit (kB/s)")}
      <input type="number" name="rate" min={0} max={Math.floor(0xffffffff / 8)} defaultValue={rate ?? 0}
        required autoFocus disabled={busy || !!retry || !available} />
    </label>
    <small>{t("Brug 0 for ubegrænset.", "Use 0 for unlimited.")}</small>
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    <div className="form-actions">
      {retry ? <button type="button" className="primary" disabled={busy} onClick={() => void send(retry)}>{t("Prøv igen", "Retry")}</button> :
        <button type="submit" className="primary" disabled={busy || !available}>{t("Gem", "Save")}</button>}
      <button type="button" className="secondary" disabled={busy} onClick={onClose}>
        {t("Annullér", "Cancel")}
      </button>
    </div>
  </form>;
}

function VMNetworkHotplugControl({ vm, csrf, t, onQueued }: {
  vm: Resource; csrf: string; t: Translate; onQueued: (jobID: string) => void;
}) {
  type LayoutRequest = { id: string; revision: string; enabled: boolean };
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [retry, setRetry] = useState<LayoutRequest>();

  async function save() {
    if (busy || !vm.configurationRevision) return;
    const input = retry ?? { id: crypto.randomUUID(), revision: vm.configurationRevision, enabled: !vm.networkHotplug };
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/network-hotplug", "PATCH", input, csrf);
      setRetry(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRetry(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  return <>
    <button className="secondary" type="button" disabled={busy} onClick={() => void save()}>
      {retry ? t("Prøv igen", "Retry") : vm.networkHotplug ? t("Slå netkort under drift fra", "Disable live network attachment") :
        t("Klargør netkort under drift", "Enable live network attachment")}
    </button>
    {failure != null && <small className="error" role="alert">{errorText(failure, t)}</small>}
  </>;
}
