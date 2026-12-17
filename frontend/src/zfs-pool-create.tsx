import { StudioBoard } from "./studio-board";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, type ZFSPoolCreateJob, type ZFSPoolCreatePlan, type ZFSPoolDisk, type ZFSPoolLayout } from "./api";
import { errorText, type Translate } from "./i18n";

const layouts: Record<ZFSPoolLayout, { label: [string, string]; minimum: number }> = {
  single: { label: ["Enkelt disk", "Single disk"], minimum: 1 },
  mirror: { label: ["Spejl", "Mirror"], minimum: 2 },
  raidz1: { label: ["RAIDZ1", "RAIDZ1"], minimum: 3 },
  raidz2: { label: ["RAIDZ2", "RAIDZ2"], minimum: 4 },
  raidz3: { label: ["RAIDZ3", "RAIDZ3"], minimum: 5 },
};

const blockedLabels: Record<NonNullable<ZFSPoolDisk["blocked"]>, [string, string]> = {
  unstable: ["Diskidentiteten kunne ikke bekræftes", "Disk identity could not be verified"],
  nonlocal: ["Ikke en lokal disk", "Not a local disk"],
  readonly: ["Skrivebeskyttet", "Read-only"],
  removable: ["Flytbar disk", "Removable disk"],
  too_small: ["For lille", "Too small"],
  in_use: ["I brug eller partitioneret", "In use or partitioned"],
  signature: ["Eksisterende signatur", "Existing signature"],
  unavailable: ["Kunne ikke kontrolleres", "Could not be checked"],
  identity_conflict: ["Diskidentiteten forekommer flere gange", "Disk identity occurs more than once"],
};

export function poolLayoutLabel(layout: ZFSPoolLayout, t: Translate) { return t(...layouts[layout].label); }

export default function ZFSPoolCreate({ hostId, hostName, capacity, csrf, t, onQueued, onClose }: {
  hostId: string; hostName: string; capacity: (bytes?: number) => string; csrf: string; t: Translate;
  onQueued: (id: string) => void; onClose: () => void;
}) {
  const [disks, setDisks] = useState<ZFSPoolDisk[]>();
  const [loadError, setLoadError] = useState<unknown>(null);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const [refresh, setRefresh] = useState(0);
  const [selected, setSelected] = useState<Record<string, string>>({});
  const [name, setName] = useState("");
  const [layout, setLayout] = useState<ZFSPoolLayout>("mirror");
  const [confirmation, setConfirmation] = useState("");
  const [saving, setSaving] = useState(false);
  const pending = useRef(false);
  const request = useRef<{ id: string; plan: string } | undefined>(undefined);
  const base = "/hosts/" + encodeURIComponent(hostId) + "/storage/zfs";
  const title = t("Opret ZFS-pulje på ", "Create ZFS pool on ") + hostName;

  useEffect(() => {
    let active = true;
    void api<{ disks: ZFSPoolDisk[] }>(base + "/pool-candidates").then(result => {
      if (!active) return;
      setDisks(result.disks);
      setSelected(previous => Object.fromEntries(result.disks
        .filter(disk => !disk.blocked && disk.revision === previous[disk.id])
        .map(disk => [disk.id, disk.revision])));
    }, error => { if (active) setLoadError(error); });
    return () => { active = false; };
  }, [base, refresh]);

  const chosen = disks?.filter(disk => !disk.blocked && selected[disk.id] === disk.revision) ?? [];
  const maximum = layout === "single" ? 1 : 16;
  function selectDisk(disk:ZFSPoolDisk,checked:boolean){
    if(saving||pending.current||disk.blocked||(checked&&chosen.length>=maximum))return;
    const next={...selected};
    if(checked)next[disk.id]=disk.revision;
    else delete next[disk.id];
    setSelected(next);
    setConfirmation("");
  }
  const minimum = layouts[layout].minimum;
  const nameOK = /^[a-zA-Z][a-zA-Z0-9._:-]{0,62}$/.test(name) && !/^(?:log$|mirror|raidz|draid|spare)/i.test(name);
  const ready = nameOK && chosen.length >= minimum && chosen.length <= maximum && confirmation === name;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!ready || pending.current) return;
    const plan: ZFSPoolCreatePlan = { name, layout, disks: chosen.map(({ id, revision }) => ({ id, revision })) };
    const serialized = JSON.stringify(plan);
    if (request.current?.plan !== serialized) request.current = { id: crypto.randomUUID(), plan: serialized };
    pending.current = true;
    setSaving(true);
    setSubmitError(null);
    try {
      const job = await api<ZFSPoolCreateJob>(base + "/pools", "POST", { id: request.current.id, confirmation, ...plan }, csrf);
      onQueued(job.id);
    } catch (error) {
      setSubmitError(error);
    } finally {
      pending.current = false;
      setSaving(false);
    }
  }

  return <section id="zfs-pool-create" aria-label={title}>
    <header className="section-heading">
      <h3>{title}</h3>
      <button className="secondary" type="button" disabled={saving || (!disks && loadError === null)}
        onClick={() => { setDisks(undefined); setLoadError(null); setConfirmation(""); setRefresh(count => count + 1); }}>
        {t("Kontrollér diske igen", "Check disks again")}
      </button>
    </header>
    {loadError !== null && <p className="error" role="alert">{errorText(loadError, t)}</p>}
    {!disks && loadError === null && <p className="empty" role="status">{t("Kontrollerer diske på værten…", "Checking disks on the host…")}</p>}
    {disks && <form className="fields" onSubmit={submit} aria-label={title}>
      <label>{t("Puljens navn", "Pool name")}
        <input value={name} onChange={event => { setName(event.target.value); setConfirmation(""); }} maxLength={63} required disabled={saving} />
      </label>
      <label>{t("Diskopsætning", "Disk layout")}
        <select value={layout} onChange={event => { setLayout(event.target.value as ZFSPoolLayout); setConfirmation(""); }} disabled={saving}>
          {(Object.keys(layouts) as ZFSPoolLayout[]).map(option => <option value={option} key={option}>{poolLayoutLabel(option, t)}</option>)}
        </select>
      </label>
      {name && !nameOK && <p className="error full" role="alert">
        {t("Brug et ledigt puljenavn med 1–63 tegn, der starter med et bogstav.", "Use a pool name of 1–63 characters starting with a letter.")}
      </p>}
      <p className="field-note full">{layout === "single" ?
        t("En enkelt disk giver ingen redundans.", "A single disk provides no redundancy.") :
        t("Vælg mindst ", "Select at least ") + minimum + t(" diske.", " disks.")}</p>
      <StudioBoard label={t("Sammensæt puljen","Plan pool membership")} t={t} disabled={saving}
        cards={disks.filter(d=>!d.blocked).map(d=>({id:JSON.stringify([d.id,d.revision]),title:d.device,
          note:capacity(d.sizeBytes)+(selected[d.id]===d.revision?t(" · Valgt"," · Selected"):"")}))}
        targets={[{id:"add",title:poolLayoutLabel(layout,t),note:chosen.length+" / "+maximum+" · "+chosen.map(d=>d.device).join(", ")},
          {id:"remove",title:t("Fravælg disk","Deselect disk")}]}
        allowed={(id,target)=>target==="add"?chosen.length<maximum&&!chosen.some(d=>JSON.stringify([d.id,d.revision])===id):chosen.some(d=>JSON.stringify([d.id,d.revision])===id)}
        move={(id,target)=>{
          const disk=disks.find(d=>JSON.stringify([d.id,d.revision])===id);
          if(disk)selectDisk(disk,target==="add");
        }}/>
      {disks.length === 0 ? <p className="empty full">{t("Værten fandt ingen diske.", "The host found no disks.")}</p> :
        <div className="table-wrap full">
          <table className="resource-table" aria-label={t("Kontrollerede diske", "Checked disks")}>
            <thead><tr>
              <th scope="col">{t("Disk", "Disk")}</th><th scope="col">{t("Serienummer", "Serial number")}</th>
              <th scope="col">{t("Kapacitet", "Capacity")}</th><th scope="col">{t("Diskstatus", "Disk status")}</th>
            </tr></thead>
            <tbody>{disks.map(disk => {
              const checked = selected[disk.id] === disk.revision;
              return <tr key={disk.id}>
                <th scope="row">
                  <label>
                    <input type="checkbox" checked={checked} aria-label={t("Vælg disk ", "Select disk ") + disk.device}
                      disabled={saving || Boolean(disk.blocked) || (!checked && chosen.length >= maximum)}
                      onChange={event=>selectDisk(disk,event.target.checked)} />
                    <code>{disk.device}</code> {disk.model}
                  </label>
                  {disk.byId && <small className="mono digest">{disk.byId}</small>}
                </th>
                <td>{disk.serial || "—"}</td><td>{capacity(disk.sizeBytes)}</td>
                <td>{disk.blocked ? t(...blockedLabels[disk.blocked]) : t("Tilgængelig", "Available")}</td>
              </tr>;
            })}</tbody>
          </table>
        </div>}
      {chosen.length > 0 && <p className="field-note full">
        {t("BBHyper skriver ZFS-labels på de valgte diske. Skriv puljens navn for at bekræfte.", "BBHyper writes ZFS labels to the selected disks. Type the pool name to confirm.")}
      </p>}
      <label>{t("Bekræft puljens navn", "Confirm pool name")}
        <input value={confirmation} onChange={event => setConfirmation(event.target.value)}
          required maxLength={63} disabled={saving || !nameOK || chosen.length < minimum || chosen.length > maximum} />
      </label>
      {submitError !== null && <p className="error full" role="alert">{errorText(submitError, t)}</p>}
      <div className="vm-form-actions full">
        <button type="button" className="secondary" disabled={saving} onClick={onClose}>{t("Annuller", "Cancel")}</button>
        <button type="submit" className="primary" disabled={!ready || saving}>
          {saving ? t("Sætter i kø…", "Queuing…") : t("Opret ZFS-pulje", "Create ZFS pool")}
        </button>
      </div>
    </form>}
  </section>;
}
