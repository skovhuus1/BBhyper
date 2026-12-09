import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type PortMirrorPlan, type PortMirrorPreview, type Resource } from "./api";
import { errorText, type Translate } from "./i18n";

export function PortMirroring({ host, resources, active, csrf, t }: {
  host: Host; resources: Resource[]; active: boolean; csrf?: string; t: Translate;
}) {
  const [mirrors, setMirrors] = useState<PortMirrorPlan[]>();
  const [revision, setRevision] = useState(0);
  const [sourceKey, setSourceKey] = useState("");
  const [analyzerKey, setAnalyzerKey] = useState("");
  const [preview, setPreview] = useState<PortMirrorPreview>();
  const [loading, setLoading] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [notice, setNotice] = useState("");
  const mutation = useRef<AbortController>(undefined);
  const previewDetails = useRef<HTMLDListElement>(null);
  const sourcePicker = useRef<HTMLSelectElement>(null);
  const path = `/hosts/${host.id}/network/mirrors`;
  const ready = host.status === "reachable" && host.capabilities.portMirroring === true;
  const hostVMs = resources.filter(vm => vm.kind === "vm" && vm.hostId === host.id);
  const names = new Map(hostVMs.map(vm => [vm.externalId, vm.name]));
  const adapters = hostVMs.filter(vm => vm.status === "running" && !vm.stale).flatMap(vm => [
    ...(vm.networkVlan ? [{ slot: 0, vlan: vm.networkVlan }] : []),
    ...(vm.additionalNetworkAdapters ?? []).filter(adapter => adapter.vlan),
  ].map(adapter => ({ ...adapter, vm: vm.externalId, key: vm.externalId + "/" + adapter.slot })));
  const source = adapters.find(adapter => adapter.key === sourceKey);
  const analyzers = adapters.filter(adapter => adapter.vm !== source?.vm);
  const analyzer = analyzers.find(adapter => adapter.key === analyzerKey);
  const endpoint = (id: string, slot: number, vlan: number) =>
    (names.get(id) ?? id) + ` · VIF #${slot} · VLAN ${vlan}`;
  const previewCurrent = preview && source && analyzer &&
    preview.sourceVM === source.vm && preview.sourceSlot === source.slot && preview.sourceVlan === source.vlan &&
    preview.analyzerVM === analyzer.vm && preview.analyzerSlot === analyzer.slot && preview.analyzerVlan === analyzer.vlan;

  useEffect(() => {
    if (!active || !ready || !csrf) return;
    const controller = new AbortController();
    setLoading(true);
    void api<PortMirrorPlan[]>(path, "GET", undefined, undefined, { signal: controller.signal }).then(list => {
      if (!controller.signal.aborted) setMirrors(list);
    }, failure => {
      if (!controller.signal.aborted) setError(failure);
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [active, ready, csrf, path, revision]);

  useEffect(() => () => mutation.current?.abort(), []);
  useEffect(() => { if (preview) previewDetails.current?.focus(); }, [preview]);

  function refresh() {
    setError(null);
    setRevision(value => value + 1);
  }

  async function change(action: "preview" | "start" | "stop", stopID?: string) {
    if (!ready || !csrf || mutation.current) return;
    if (action === "preview" && (!source || !analyzer)) return;
    if (action === "start" && !previewCurrent) return;
    if (action === "stop" && !stopID) return;
    const controller = new AbortController();
    mutation.current = controller;
    setPending(true);
    setError(null);
    setNotice("");
    const options = { signal: controller.signal };
    try {
      if (action === "preview" && source && analyzer) {
        const plan = await api<PortMirrorPreview>(path + "/preview", "POST", {
          id: crypto.randomUUID(), sourceVM: source.vm, sourceSlot: source.slot,
          analyzerVM: analyzer.vm, analyzerSlot: analyzer.slot,
        }, csrf, options);
        if (!controller.signal.aborted) setPreview(plan);
      } else {
        const stopping = action === "stop";
        await api<void>(stopping ? path + "/" + stopID + "/stop" : path, "POST", stopping ? {} : preview, csrf, options);
        if (controller.signal.aborted) return;
        setPreview(undefined);
        setNotice(stopping ? t("Portspegling stoppet.", "Port mirroring stopped.") : t("Portspegling startet.", "Port mirroring started."));
        refresh();
      }
    } catch (failure) {
      if (controller.signal.aborted) return;
      if (failure instanceof RequestError && ["port_mirror_preview_required", "port_mirror_changed", "port_mirror_stopped"].includes(failure.code)) {
        setPreview(undefined);
      }
      setError(failure);
      if (action !== "preview") setRevision(value => value + 1);
    } finally {
      mutation.current = undefined;
      if (!controller.signal.aborted) setPending(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void change(preview ? "start" : "preview");
  }

  const title = t("Portspegling", "Port mirroring");
  return <section className="surface guest-uplinks" aria-label={title}>
    <h2 className="section-heading">{title}</h2>
    {!ready ? <p className="empty">{host.status !== "reachable" ?
      t("Værten er utilgængelig.", "The host is unreachable.") :
      t("Værten understøtter endnu ikke portspejling fra webpanelet.", "The host does not yet support port mirroring from the web panel.")}</p> :
      <form className="guest-uplink-form" onSubmit={submit}>
        {error !== null && <p className="error" role="alert">{errorText(error, t)}</p>}
        {notice && <p className="field-note" role="status">{notice}</p>}
        <div className="form-actions">
          <button type="button" className="secondary" disabled={pending || loading} onClick={refresh}>
            {t("Opdatér status", "Refresh status")}
          </button>
          {loading && <span className="field-note" role="status">{t("Henter portspejlinger…", "Loading port mirrors…")}</span>}
        </div>
        {mirrors?.length === 0 && <p className="field-note">{t("Ingen aktive portspejlinger på værten.", "No active port mirrors on the host.")}</p>}
        {!!mirrors?.length && <div className="table-wrap">
          <table aria-label={t("Aktive portspejlinger", "Active port mirrors")}>
            <thead><tr><th scope="col">{t("Kilde", "Source")}</th><th scope="col">{t("Analyseport", "Analysis port")}</th>
              <th scope="col">{t("Handling", "Action")}</th></tr></thead>
            <tbody>{mirrors.map(mirror => <tr key={mirror.id}>
              <td>{endpoint(mirror.sourceVM, mirror.sourceSlot, mirror.sourceVlan)}</td>
              <td>{endpoint(mirror.analyzerVM, mirror.analyzerSlot, mirror.analyzerVlan)}</td>
              <td><button type="button" className="secondary" disabled={!csrf || pending || loading}
                onClick={() => void change("stop", mirror.id)}>{t("Stop spejling", "Stop mirror")}</button></td>
            </tr>)}</tbody>
          </table>
        </div>}
        {preview ? <>
          <dl className="properties guest-uplink-properties" tabIndex={-1} ref={previewDetails}
            aria-label={t("Forhåndsvisning af portspejling", "Port mirror preview")}>
            <dt>{t("Kilde", "Source")}</dt><dd>{endpoint(preview.sourceVM, preview.sourceSlot, preview.sourceVlan)}</dd>
            <dt>{t("Analyseport", "Analysis port")}</dt><dd>{endpoint(preview.analyzerVM, preview.analyzerSlot, preview.analyzerVlan)}</dd>
          </dl>
          <p className="field-note">{t("Analyseporten modtager kopier af ind- og udgående trafik fra kilden. Portens normale trafik er afbrudt, mens spejlingen er aktiv.",
            "The analysis port receives copies of incoming and outgoing traffic from the source. Its normal traffic is interrupted while the mirror is active.")}</p>
          {!previewCurrent && <p className="field-note">{t("Netkortene er ændret. Gå tilbage og forhåndsvis igen.", "The adapters have changed. Go back and preview again.")}</p>}
          <div className="form-actions">
            <button type="button" className="secondary" disabled={pending} onClick={() => {
              setPreview(undefined);
              setError(null);
              requestAnimationFrame(() => sourcePicker.current?.focus());
            }}>{t("Tilbage", "Back")}</button>
            <button type="submit" className="primary" disabled={!previewCurrent || pending}>{t("Start spejling", "Start mirror")}</button>
          </div>
        </> : <>
          <div className="form-actions guest-uplink-picker">
            <label>{t("Kildens netkort", "Source adapter")}
              <select ref={sourcePicker} value={source?.key ?? ""} disabled={pending} onChange={event => {
                setSourceKey(event.target.value);
                setAnalyzerKey("");
                setError(null);
              }}>
                <option value="">{t("Vælg kilde", "Select source")}</option>
                {adapters.map(port => <option key={port.key} value={port.key}>{endpoint(port.vm, port.slot, port.vlan)}</option>)}
              </select>
            </label>
            <label>{t("Analysemaskinens netkort", "Analysis VM adapter")}
              <select value={analyzer?.key ?? ""} disabled={!source || pending} onChange={event => setAnalyzerKey(event.target.value)}>
                <option value="">{t("Vælg analyseport", "Select analysis port")}</option>
                {analyzers.map(port => <option key={port.key} value={port.key}>{endpoint(port.vm, port.slot, port.vlan)}</option>)}
              </select>
            </label>
            <button type="submit" className="primary" disabled={!csrf || !source || !analyzer || pending}>
              {t("Forhåndsvis", "Preview")}
            </button>
          </div>
          {new Set(adapters.map(port => port.vm)).size < 2 && <p className="field-note">
            {t("Start to VM’er på denne vært med hvert sit tilsluttede netkort for at oprette en spejling.",
              "Start two VMs on this host with an attached adapter each to create a port mirror.")}
          </p>}
        </>}
      </form>}
  </section>;
}
