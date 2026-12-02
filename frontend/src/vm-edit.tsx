import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Settings = Omit<VMEditJob["request"], "vmId">;
type Submission = Settings & { id: string };
type Draft = Settings & { groups: NonNullable<Host["capabilities"]["portGroups"]> };

export function VMEdit({ vm, host, csrf, t, onQueued, initiallyOpen = false }: {
  vm: Resource;
  host: Host;
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
  initiallyOpen?: boolean;
}) {
  const [base, setBase] = useState<Draft | undefined>(() => initiallyOpen ? draft() : undefined);
  const [repeat, setRepeat] = useState<Submission>();
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const groups = base?.groups ?? [];
  const stopped = !vm.stale && vm.status === "stopped";
  const revision = vm.configurationRevision;
  const obsolete = base !== undefined && revision !== base.revision;

  function draft(): Draft | undefined {
    if (!vm.configurationRevision || !vm.cpuCapacity || !vm.totalMemory) return undefined;
    return {
      revision: vm.configurationRevision, name: vm.name, vcpus: vm.cpuCapacity,
      memoryMiB: vm.totalMemory / 2 ** 20, networkVlan: vm.networkVlan ?? 0,
      networkGeneration: vm.networkGeneration, groups: host.capabilities.portGroups ?? [],
    };
  }

  function open() {
    setFailure(null);
    setBase(draft());
  }

  async function send(request: Submission) {
    if (busy || !csrf) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>("/hosts/" + host.id + "/vms/" + vm.externalId + "/configuration", "PATCH", request, csrf);
      setRepeat(undefined);
      setBase(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      if (!(error instanceof RequestError) || error.status >= 500) setRepeat(request);
      else setRepeat(undefined);
    } finally {
      setBusy(false);
    }
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!base || obsolete || !stopped || repeat) return;
    const data = new FormData(event.currentTarget);
    const option = data.get("networkVlan");
    if (option === null) {
      setFailure(new RequestError(409,"vm_network_missing"));
      return;
    }
    const networkVlan = Number(option);
    const generation = groups.find(group => group.vlan === networkVlan)?.generation;
    void send({ id: crypto.randomUUID(), revision: base.revision, name: String(data.get("name")),
      vcpus: Number(data.get("vcpus")), memoryMiB: Number(data.get("memoryMiB")), networkVlan,
      networkGeneration: networkVlan === base.networkVlan ? base.networkGeneration ?? generation : generation,
    });
  }

  return <section className="vm-edit-controls" aria-label={t("VM-konfiguration", "VM configuration")}>
    {base ? <form className="installation-confirmation" onSubmit={save}>
      <fieldset className="vm-edit-fields" disabled={busy || Boolean(repeat)}>
        <label>{t("Navn", "Name")}<input name="name" defaultValue={base.name} required maxLength={160} /></label>
        <label>vCPU<input name="vcpus" type="number" defaultValue={base.vcpus} min={1} required /></label>
        <label>RAM (MiB)<input name="memoryMiB" type="number" defaultValue={base.memoryMiB} min={1} required /></label>
        <label><span id="edit-vm-network-label">{t("Portgruppe", "Port group")}</span>
          <select aria-labelledby="edit-vm-network-label" name="networkVlan" defaultValue={base.networkVlan} required>
            <option value={0}>{t("Frakoblet", "Disconnected")}</option>
            {base.networkVlan !== 0 && !groups.some(group => group.vlan === base.networkVlan) &&
              <option value={base.networkVlan} disabled>VLAN {base.networkVlan} · {t("Utilgængelig", "Unavailable")}</option>}
            {groups.map(group => <option key={group.vlan} value={group.vlan}>{group.name} · VLAN {group.vlan}</option>)}
          </select>
        </label>
      </fieldset>
      {obsolete && !repeat && <p className="error" role="alert">
        {t("Konfigurationen på værten er ændret. Åbn redigeringen igen.", "The host configuration changed. Open the editor again.")}
      </p>}
      {!stopped && !repeat && <p className="error" role="alert">
        {t("Stop VM’en før du gemmer ændringerne.", "Stop the VM before saving changes.")}
      </p>}
      {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
      <div className="vm-power-actions">
        <button type="button" className="secondary" disabled={busy} onClick={() => {setBase(undefined); setRepeat(undefined);}}>
          {t("Luk redigering", "Close editor")}
        </button>
        {repeat ? <button type="button" className="primary" disabled={!csrf || busy} onClick={() => void send(repeat)}>
          {t("Prøv samme redigering igen", "Retry the same edit")}
        </button> : <button type="submit" className="primary" disabled={!csrf || busy || obsolete || !stopped}>
          {t("Gem VM-konfiguration", "Save VM configuration")}
        </button>}
      </div>
    </form> : <button type="button" className="secondary" disabled={!csrf || !stopped || !revision || !vm.cpuCapacity || !vm.totalMemory}
      onClick={open} title={!stopped ? t("VM’en skal være stoppet", "The VM must be stopped") : undefined}>
      {t("Redigér VM", "Edit VM")}
    </button>}
  </section>;
}
