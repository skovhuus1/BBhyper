import { StudioBoard } from "./studio-board";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type GuestUplink, type GuestUplinkJob, type GuestUplinkPreview, type Host } from "./api";
import { errorText, type Translate } from "./i18n";

const maxVLANs = 64;

export function GuestUplinks({ host, active, csrf, t, onQueued }: {
  host: Host; active: boolean; csrf?: string; t: Translate; onQueued: (id: string) => void;
}) {
  const [refresh, setRefresh] = useState(0);
  const [ports, setPorts] = useState<GuestUplink[]>();
  const [adding, setAdding] = useState(false);
  const [interfaceName, setInterface] = useState("");
  const [selection, setSelection] = useState<number[]>([]);
  const [untagged, setUntagged] = useState(false);
  const [lanDefault, setLANDefault] = useState(false);
  const [preview, setPreview] = useState<{ id: string; plan: GuestUplinkPreview }>();
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const request = useRef<AbortController>(undefined);
  const portPicker = useRef<HTMLSelectElement>(null);
  const previewDetails = useRef<HTMLDListElement>(null);
  const path = `/hosts/${host.id}/network/uplinks`;
  const reachable = host.status === "reachable";
  const supported = host.capabilities.guestUplinkManagement === true;
  const supportsLAN = host.capabilities.guestLANUplink === true;
  const port = ports?.find(item => item.device.interface === interfaceName);
  const availablePorts = (ports ?? []).filter(item => !item.blocked && !item.binding);
  const attachedPorts = (ports ?? []).filter(item => item.binding);
  const groups = (host.capabilities.portGroups ?? []).filter(group => group.vlan > 1 && !group.internetSharing);
  const bindingVLANs = port?.binding?.groups.map(group => group.vlan) ?? [];
  const displayedVLANs = preview ? preview.plan.before?.groups.map(group => group.vlan) ?? [] : bindingVLANs;
  const sameSelection = selection.length === bindingVLANs.length && selection.every((vlan, index) => vlan === bindingVLANs[index]) &&
    untagged === Boolean(port?.binding?.untagged) && lanDefault === Boolean(port?.binding?.lanDefault);
  const describeConnection = (access: boolean, defaultLAN: boolean) => [
    access ? t("Utagget LAN", "Untagged LAN") : t("VLAN-trunk", "VLAN trunk"),
    defaultLAN ? t("Standard for nye VM’er", "Default for new VMs") : undefined,
  ].filter(Boolean).join(" · ");
  const label = (vlan: number) => {
    const group = groups.find(item => item.vlan === vlan);
    return group ? `${group.name} (VLAN ${vlan})` : `VLAN ${vlan}`;
  };

  useEffect(() => {
    if (!active || !reachable || !supported) return;
    const controller = new AbortController();
    void api<GuestUplink[]>(path, "GET", undefined, undefined, { signal: controller.signal }).then(items => {
      if (!controller.signal.aborted) setPorts(items);
    }, error => {
      if (!controller.signal.aborted) setFailure(error);
    });
    return () => controller.abort();
  }, [active, reachable, supported, path, refresh]);

  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => { if (preview) previewDetails.current?.focus(); }, [preview]);

  function assign(vlan:number,add:boolean) {
    if(busy||preview||!port||port.blocked||!csrf||!groups.some(group=>group.vlan===vlan))return;
    if(untagged){if(add)setSelection([vlan]);return}
    if(add&&(selection.includes(vlan)||selection.length>=maxVLANs))return;
    const next=add?[...selection,vlan].sort((a,b)=>a-b):selection.filter(id=>id!==vlan);
    setSelection(next);
    if(next.length!==1)setLANDefault(false);
  }

  function choosePort(name: string) {
    setInterface(name);
    const binding = ports?.find(item => item.device.interface === name)?.binding;
    const preferred = supportsLAN && !attachedPorts.some(item => item.binding?.lanDefault) && groups.find(group => group.name === "LAN");
    setSelection(binding?.groups.map(group => group.vlan) ?? (preferred ? [preferred.vlan] : []));
    setUntagged(binding ? Boolean(binding.untagged) : supportsLAN);
    setLANDefault(binding ? Boolean(binding.lanDefault) : supportsLAN && !attachedPorts.some(item => item.binding?.lanDefault));
    setPreview(undefined);
    setFailure(null);
    setSubmitted(false);
  }

  function reload() {
    setAdding(false);
    choosePort("");
    setPorts(undefined);
    setRefresh(previous => previous + 1);
  }

  async function send(remove = false) {
    if (!csrf || !reachable || !supported || !port || port.blocked || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    const options = { signal: controller.signal };
    setBusy(true);
    setFailure(null);
    try {
      if (preview) {
        const job = await api<GuestUplinkJob>(path, "POST", { id: preview.id, ...preview.plan }, csrf, options);
        if (controller.signal.aborted) return;
        reload();
        setSubmitted(true);
        onQueued(job.id);
      } else {
        const id = crypto.randomUUID();
        const plan = await api<GuestUplinkPreview>(path + "/preview", "POST", {
          id, interface: port.device.interface, ...(remove ? { remove: true } : {
            vlans: selection, ...(untagged ? { untagged: true } : {}), ...(lanDefault ? { lanDefault: true } : {}),
          }),
        }, csrf, options);
        if (!controller.signal.aborted) setPreview({ id, plan });
      }
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error instanceof RequestError && error.code === "uplink_preview_required") setPreview(undefined);
      setFailure(error);
    } finally {
      request.current = undefined;
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (preview || (selection.length > 0 && !sameSelection)) void send();
  }

  return <section className="surface guest-uplinks">
    <h2 className="section-heading">{t("Fysiske porte (uplinks)", "Physical ports (uplinks)")}</h2>
    {!reachable || !supported ? <p className="empty">{!reachable ? t("Værten er utilgængelig.", "The host is unreachable.") :
      t("Værten understøtter endnu ikke styring af fysiske gæsteporte.", "This host does not yet support guest uplink management.")}</p> :
      <form className="guest-uplink-form" onSubmit={submit}>
        {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
        {submitted && <p className="field-note" role="status">{t("Ændringen er sat i kø.", "The change is queued.")}</p>}
        {!ports && failure === null && <p className="field-note" role="status">{t("Henter fysiske porte…", "Loading physical ports…")}</p>}
        {ports?.length === 0 && <p className="field-note">{t("Værten rapporterer ingen fysiske Ethernet-porte.", "The host reports no physical Ethernet ports.")}</p>}
        {!preview && attachedPorts.length > 0 && <div className="table-wrap">
          <table aria-label={t("Tilsluttede uplinks", "Connected uplinks")}>
            <thead><tr><th scope="col">{t("Port", "Port")}</th><th scope="col">{t("Portgrupper", "Port groups")}</th>
              <th scope="col">{t("Kabelforbindelse", "Physical link")}</th><th scope="col">{t("Handlinger", "Actions")}</th></tr></thead>
            <tbody>{attachedPorts.map(item => <tr key={item.device.interface}>
              <td>{item.device.interface}</td><td>{item.binding?.groups.map(group => label(group.vlan)).join(", ")}
                {supportsLAN && <small className="field-note">{describeConnection(Boolean(item.binding?.untagged), Boolean(item.binding?.lanDefault))}</small>}</td>
              <td>{item.linkUp ? t("Oppe", "Up") : t("Nede", "Down")}</td>
              <td><button className="secondary" type="button" disabled={busy} onClick={() => {
                setAdding(false);
                choosePort(item.device.interface);
              }}>{t("Vis uplink", "Show uplink")} {item.device.interface}</button></td>
            </tr>)}</tbody>
          </table>
        </div>}
        {!preview && <div className="form-actions guest-uplink-picker">
          {!!ports?.length && <label>{adding ? t("Ledig uplinkport", "Available uplink port") : t("Fysisk port", "Physical port")}
            <select ref={portPicker} value={interfaceName} onChange={event => choosePort(event.target.value)} disabled={busy}>
              <option value="">{t("Vælg en port", "Select a port")}</option>
              {(adding ? availablePorts : ports).map(item => <option value={item.device.interface} key={item.device.interface}>
                {item.device.interface} · {item.blocked ? t("Beskyttet", "Protected") : item.binding ? t("Tilsluttet gæsteswitch", "Attached to guest switch") : t("Ledig", "Available")}
              </option>)}
            </select>
          </label>}
          {csrf && ports && <button className={adding ? "secondary" : "primary"} type="button"
            disabled={busy || (!adding && !availablePorts.length)} onClick={() => {
              choosePort("");
              setAdding(!adding);
              requestAnimationFrame(() => portPicker.current?.focus());
            }}>{adding ? t("Annullér tilføjelse", "Cancel adding") : t("Tilføj uplink", "Add uplink")}</button>}
          {(ports || failure !== null) && <button className="secondary" type="button" disabled={busy} onClick={reload}>{t("Opdatér porte", "Refresh ports")}</button>}
        </div>}
        {csrf && ports?.length && !availablePorts.length && !preview ? <p className="field-note">
          {t("Tilføj et ledigt, dedikeret Ethernet-kort på værten for at oprette endnu et uplink.",
            "Add a free, dedicated Ethernet interface to the host before connecting another uplink.")}
        </p> : null}
        {port && <>
          <dl className="properties guest-uplink-properties" ref={previewDetails} tabIndex={preview ? -1 : undefined}
            aria-label={preview ? t("Forhåndsvisning af fysisk port", "Physical port preview") : undefined}>
            <dt>{t("Vært / port", "Host / port")}</dt><dd>{host.name} / {port.device.interface}</dd>
            <dt>{t("MAC-adresse", "MAC address")}</dt><dd className="mono">{preview?.plan.device.mac ?? port.device.mac}</dd>
            <dt>{t("Kabelforbindelse", "Physical link")}</dt><dd>{port.linkUp ? t("Oppe", "Up") : t("Nede", "Down")}</dd>
            <dt>{t("Nuværende portgrupper", "Current port groups")}</dt><dd>{displayedVLANs.length ? displayedVLANs.map(label).join(", ") : "—"}</dd>
            {preview && <><dt>{t("Efter ændringen", "After the change")}</dt><dd>{preview.plan.after ?
              <>{preview.plan.after.groups.map(group => label(group.vlan)).join(", ")}
                {supportsLAN && <small className="field-note">{describeConnection(Boolean(preview.plan.after.untagged), Boolean(preview.plan.after.lanDefault))}</small>}</> :
                t("Porten frakobles gæsteswitchen", "The port is disconnected from the guest switch")}</dd></>}
          </dl>
          {port.blocked && <p className="field-note">{errorText(new RequestError(409, port.blocked), t)}</p>}
          {csrf && !port.blocked && <>
            {preview ? <p className="field-note">{t("Gæsternes eksterne trafik på de berørte VLAN kan skifte eller blive afbrudt.", "External guest traffic on the affected VLANs may change or be interrupted.")}</p> : <>
              {supportsLAN && <label>{t("Forbindelse til fysisk netværk", "Physical network connection")}
                <select value={untagged ? "access" : "trunk"} disabled={busy} onChange={event => {
                  const access = event.target.value === "access";
                  setUntagged(access);
                  if (access && selection.length > 1) setSelection([]);
                }}>
                  <option value="access">{t("Utagget LAN (routerens DHCP)", "Untagged LAN (router DHCP)")}</option>
                  <option value="trunk">{t("Tagget VLAN-trunk", "Tagged VLAN trunk")}</option>
                </select>
              </label>}
              {groups.length > 0 ? <fieldset className="guest-uplink-groups" disabled={busy}>
                <legend>{untagged ? t("Portgruppe til LAN", "Port group for LAN") : t("Portgrupper på uplinket", "Port groups on the uplink")}</legend>
                {groups.length>1&&<details className="full">
                  <summary>{t("Forbind portgrupper grafisk","Map port groups")}</summary>
                  <StudioBoard key={interfaceName+String(untagged)} t={t} disabled={busy} label={untagged?t("Utagget LAN","Untagged LAN"):"802.1Q"}
                    cards={groups.map(g=>({id:String(g.vlan),title:label(g.vlan),note:selection.includes(g.vlan)?interfaceName:undefined}))}
                    targets={[{id:"add",title:interfaceName,note:selection.map(label).join(", ")||"—"},
                      ...(!untagged?[{id:"remove",title:t("Fravælg VLAN","Deselect VLAN")}]:[])]}
                    allowed={(v,id)=>id==="add"?!selection.includes(+v)&&(untagged||selection.length<maxVLANs):selection.includes(+v)}
                    move={(v,id)=>assign(+v,id==="add")}/>
                </details>}
                <div className="shared-port-group-hosts">{groups.map(group => <label className="shared-port-group-choice" key={group.vlan}>
                  {untagged ? <input type="radio" name="guest-lan-port-group" checked={selection.includes(group.vlan)}
                    onChange={() => assign(group.vlan,true)} /> :
                    <input type="checkbox" checked={selection.includes(group.vlan)} disabled={!selection.includes(group.vlan) && selection.length >= maxVLANs}
                      onChange={event=>assign(group.vlan,event.target.checked)} />}
                  {label(group.vlan)}
                </label>)}</div>
                {selection.length === maxVLANs && <p className="field-note">{t("Højst 64 portgrupper pr. uplink.", "Up to 64 port groups per uplink.")}</p>}
              </fieldset> : <p className="field-note">{t("Opret en portgruppe med VLAN 2 eller højere for at tilslutte denne port.", "Create a port group with VLAN 2 or higher to connect this port.")}</p>}
              {supportsLAN && selection.length === 1 && <label className="shared-port-group-choice">
                <input type="checkbox" checked={lanDefault} disabled={busy} onChange={event => setLANDefault(event.target.checked)} />
                {t("Brug som LAN-standard for nye VM’er", "Use as the LAN default for new VMs")}
              </label>}
            </>}
            <div className="form-actions">
              {preview && <button className="secondary" type="button" disabled={busy} onClick={() => {
                setPreview(undefined);
                setFailure(null);
                requestAnimationFrame(() => portPicker.current?.focus());
              }}>{t("Tilbage", "Back")}</button>}
              {!preview && port.binding && <button className="secondary" type="button" disabled={busy} onClick={() => void send(true)}>{t("Forhåndsvis frakobling", "Preview disconnection")}</button>}
              <button className="primary" type="submit" disabled={busy || (!preview && (!selection.length || sameSelection))}>
                {busy ? t("Arbejder…", "Working…") : preview ? t("Godkend ændring", "Approve change") : t("Forhåndsvis", "Preview")}
              </button>
            </div>
          </>}
        </>}
      </form>}
  </section>;
}
