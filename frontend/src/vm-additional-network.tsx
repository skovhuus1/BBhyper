import { useId, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMAdditionalNetworkAdapter, type VMEditJob, type VMNICModel } from "./api";
import { errorText, type Translate } from "./i18n";
import { portGroupLabel } from "./vms";
import { nicModelLabel } from "./vm-nic-model";

type AdapterSelection = Pick<VMAdditionalNetworkAdapter, "slot" | "vlan" | "generation" | "model">;
type AdapterRequest = { id: string; revision: string } & (
  { adapters: AdapterSelection[] } | { adapter: { slot: number; vlan: number; generation: string } }
);

function networkChoice(group: { vlan: number; generation?: string }): string {
  return group.vlan ? group.vlan + ":" + (group.generation ?? "") : "";
}

export function VMAdditionalNetworkForm({ id, vm, host, adapter, slot, plannedGroup, live, csrf, t, onQueued, onClose }: {
  plannedGroup?: {vlan:number;generation?:string};
  id: string; vm: Resource; host: Host; adapter?: VMAdditionalNetworkAdapter; slot: number; live?: boolean;
  csrf: string; t: Translate; onQueued: (jobID: string) => void; onClose: () => void;
}) {
  const heading = useId();
  const [revision] = useState(vm.configurationRevision);
  const [choice, setChoice] = useState(() => plannedGroup ? networkChoice(plannedGroup) : adapter ? networkChoice(adapter) : "");
  const [model, setModel] = useState<VMNICModel>(adapter?.model ?? "virtio-net-pci");
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [retry, setRetry] = useState<AdapterRequest>();
  const groups = host.capabilities.portGroups?.filter(group => group.generation) ?? [];
  const models: VMNICModel[] = host.capabilities.vmNicModels ?? ["virtio-net-pci"];
  const compatible = live
    ? vm.status === "running" && !vm.paused && vm.networkHotplug && host.capabilities.vmNetworkHotplug
    : vm.status === "stopped";
  const current = revision && revision === vm.configurationRevision && !vm.stale && compatible && host.status === "reachable";
  const selection = groups.find(group => networkChoice(group) === choice);
  const groupChanged = choice !== "" && !selection;
  const same = adapter && networkChoice(adapter) === choice && (adapter.model ?? "virtio-net-pci") === model;
  const validGroup = Boolean(selection) || Boolean(adapter && choice === "");

  async function send(input: AdapterRequest) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const path = "adapter" in input ? "network-hotplug" : "network-adapters";
      const job = await api<VMEditJob>(`/hosts/${vm.hostId}/vms/${vm.externalId}/${path}`, "PATCH", input, csrf);
      onClose();
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRetry(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function save(remove: boolean) {
    if (!current || !revision || busy || retry || (!remove && (!validGroup || same))) return;
    if (live) {
      if (!selection?.generation) return;
      void send({ id: crypto.randomUUID(), revision, adapter: { slot, vlan: selection.vlan, generation: selection.generation } });
      return;
    }
    const adapters = (vm.additionalNetworkAdapters ?? []).filter(entry => entry.slot !== slot)
      .map<AdapterSelection>(({ slot, vlan, generation, model }) => ({ slot, vlan, generation, model }));
    if (!remove) {
      adapters.push({ slot, vlan: selection?.vlan ?? 0, generation: selection?.generation, model });
    }
    adapters.sort((left, right) => left.slot - right.slot);
    void send({ id: crypto.randomUUID(), revision, adapters });
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    save(false);
  }

  return <form id={id} className="vm-network-policy-form vm-network-adapter-form" aria-labelledby={heading} onSubmit={submit}>
    <h4 id={heading}>{live ? t("Tilslut netkort under drift", "Attach adapter live") :
      adapter ? t("Redigér netkort", "Edit adapter") : t("Tilføj netkort", "Add adapter")} · VIF #{slot}</h4>
    {!current && <p className="error" role="alert">{t("Værtens forbindelse eller VM’ens tilstand er ændret.",
      "The host connection or VM state has changed.")}</p>}
    {!plannedGroup&&<label>{t("Vælg netværk", "Select network")}
      <select value={choice} onChange={event => setChoice(event.currentTarget.value)} autoFocus disabled={!current || busy || Boolean(retry)}>
        <option value="">{adapter ? t("Frakoblet", "Disconnected") : t("Vælg netværk…", "Select a network…")}</option>
        {groupChanged && <option value={choice} disabled>VLAN {choice.split(":")[0]} · {t("Utilgængelig", "Unavailable")}</option>}
        {groups.map(group => <option key={group.vlan} value={networkChoice(group)}>{portGroupLabel(group, t)}</option>)}
      </select>
    </label>}
    {groupChanged && !retry && <p className="field-note" role="status">{t(
      "Den valgte portgruppe er ændret eller fjernet. Vælg et netværk igen.",
      "The selected port group changed or was removed. Select a network again.")}</p>}
    {!plannedGroup && !live && models.length > 1 && <label>{t("Netkortmodel", "Adapter model")}
      <select value={model} onChange={event => setModel(event.currentTarget.value as VMNICModel)} disabled={!current || busy || Boolean(retry)}>
        {models.map(option => <option key={option} value={option}>{nicModelLabel(option)}</option>)}
      </select>
    </label>}
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {current && !retry && <p className="field-note">{live
      ? t("BBHyper tilslutter et VirtIO-netkort til den kørende VM.", "BBHyper attaches a VirtIO adapter to the running VM.")
      : t("Ændringen træder i kraft ved næste VM-start.", "The change takes effect the next time the VM starts.")}</p>}
    <div className="form-actions">
      {retry ?
        <button type="button" className="primary" disabled={busy} onClick={() => void send(retry)}>{t("Prøv igen", "Retry")}</button> :
        <button type="submit" className="primary" disabled={!current || busy || !validGroup || !!same}>
          {adapter ? t("Gem netkort", "Save adapter") : t("Tilslut netkort", "Attach adapter")}
        </button>}
      {!plannedGroup && adapter && !retry && <button type="button" className="secondary" disabled={!current || busy} onClick={() => save(true)}>
        {t("Fjern netkort", "Remove adapter")}
      </button>}
      <button type="button" className="secondary" disabled={busy} onClick={onClose}>{t("Annullér", "Cancel")}</button>
    </div>
  </form>;
}
