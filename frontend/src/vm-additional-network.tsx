import { useId, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMAdditionalNetworkAdapter, type VMEditJob, type VMNICModel } from "./api";
import { errorText, type Translate } from "./i18n";
import { portGroupLabel } from "./vms";
import { nicModelLabel } from "./vm-nic-model";

type AdapterSelection = Pick<VMAdditionalNetworkAdapter, "slot" | "vlan" | "generation" | "model">;
type AdapterRequest = { id: string; revision: string; adapters: AdapterSelection[] };

export function VMAdditionalNetworkForm({ vm, host, adapter, slot, csrf, t, onQueued, onClose }: {
  vm: Resource; host: Host; adapter?: VMAdditionalNetworkAdapter; slot: number;
  csrf: string; t: Translate; onQueued: (jobID: string) => void; onClose: () => void;
}) {
  const heading = useId();
  const [revision] = useState(vm.configurationRevision);
  const [vlan, setVlan] = useState(adapter?.vlan ?? 0);
  const [model, setModel] = useState<VMNICModel>(adapter?.model ?? "virtio-net-pci");
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [retry, setRetry] = useState<AdapterRequest>();
  const groups = host.capabilities.portGroups?.filter(group => group.generation) ?? [];
  const models: VMNICModel[] = host.capabilities.vmNicModels ?? ["virtio-net-pci"];
  const current = revision && revision === vm.configurationRevision && !vm.stale && vm.status === "stopped" && host.status === "reachable";
  const selection = groups.find(group => group.vlan === vlan);
  const same = adapter && adapter.vlan === vlan && adapter.generation === selection?.generation && (adapter.model ?? "virtio-net-pci") === model;
  const validGroup = Boolean(selection?.generation) || Boolean(adapter && vlan === 0);

  async function send(input: AdapterRequest) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>(`/hosts/${vm.hostId}/vms/${vm.externalId}/network-adapters`, "PATCH", input, csrf);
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
    const adapters = (vm.additionalNetworkAdapters ?? []).filter(entry => entry.slot !== slot)
      .map<AdapterSelection>(({ slot, vlan, generation, model }) => ({ slot, vlan, generation, model }));
    if (!remove) {
      adapters.push({ slot, vlan, generation: selection?.generation, model });
    }
    adapters.sort((left, right) => left.slot - right.slot);
    void send({ id: crypto.randomUUID(), revision, adapters });
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    save(false);
  }

  return <form className="vm-network-policy-form vm-network-adapter-form" aria-labelledby={heading} onSubmit={submit}>
    <h4 id={heading}>{adapter ? t("Redigér netkort", "Edit adapter") : t("Tilføj netkort", "Add adapter")} · VIF #{slot}</h4>
    {!current && <p className="error" role="alert">{t("Værtens forbindelse eller VM’ens tilstand er ændret.",
      "The host connection or VM state has changed.")}</p>}
    <label>{t("Vælg netværk", "Select network")}
      <select value={vlan} onChange={event => setVlan(Number(event.currentTarget.value))} autoFocus disabled={!current || busy || Boolean(retry)}>
        <option value={0}>{adapter ? t("Frakoblet", "Disconnected") : t("Vælg netværk…", "Select a network…")}</option>
        {groups.map(group => <option key={group.vlan} value={group.vlan}>{portGroupLabel(group, t)}</option>)}
      </select>
    </label>
    {models.length > 1 && <label>{t("Netkortmodel", "Adapter model")}
      <select value={model} onChange={event => setModel(event.currentTarget.value as VMNICModel)} disabled={!current || busy || Boolean(retry)}>
        {models.map(option => <option key={option} value={option}>{nicModelLabel(option)}</option>)}
      </select>
    </label>}
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    <div className="form-actions">
      {retry ?
        <button type="button" className="primary" disabled={busy} onClick={() => void send(retry)}>{t("Prøv igen", "Retry")}</button> :
        <button type="submit" className="primary" disabled={!current || busy || !validGroup || !!same}>
          {adapter ? t("Gem netkort", "Save adapter") : t("Tilslut netkort", "Attach adapter")}
        </button>}
      {adapter && !retry && <button type="button" className="secondary" disabled={!current || busy} onClick={() => save(true)}>
        {t("Fjern netkort", "Remove adapter")}
      </button>}
      <button type="button" className="secondary" disabled={busy} onClick={onClose}>{t("Annullér", "Cancel")}</button>
    </div>
  </form>;
}
