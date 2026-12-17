import { Addresses } from "./addresses";
import { PageSummary, PageTabPanel, PageTabs } from "./page-summary";
import { useState, type FormEvent, type ReactNode } from "react";
import { api, RequestError, type Host, type Job, type PortGroupPreview, type Resource } from "./api";
import { GuestUplinks } from "./guest-uplinks";
import { errorText, type Language, type Translate } from "./i18n";
import { NetworkOverview } from "./network-overview";
import { ManagementGateway } from "./management-gateway";
import { SharedPortGroups } from "./shared-port-groups";
import { SharedManagementLAN } from "./shared-management-lan";
import { PortMirroring } from "./port-mirroring";
import { VXLANConnections } from "./vxlan";

export function GuestNetworks({ editCSRF, openVM, hosts, resources, canManage, canManageGateway, canMirror, canReadMetrics, csrf, language, t, onQueued, onInventoryChanged, recentJobs, initialHostID = "", onReturn }: {
  editCSRF?: string;
  openVM?: (id:string)=>void;
  hosts: Host[];
  resources: Resource[];
  canReadMetrics: boolean;
  language: Language;
  canManage: boolean;
  canMirror?: boolean;
  canManageGateway?: boolean;
  csrf?: string;
  t: Translate;
  onQueued: (id: string) => void;
  onInventoryChanged?: () => void;
  initialHostID?: string;
  onReturn?: () => void;
  recentJobs?: ReactNode;
}) {
  const [hostID, setHostID] = useState(initialHostID);
  const [section, setSection] = useState("network-overview");
  const [name, setName] = useState("");
  const [vlan, setVlan] = useState("");
  const [action, setAction] = useState<"rename" | "remove">();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [preview, setPreview] = useState<{ id: string; hostId: string; plan: PortGroupPreview }>();
  const host = hosts.find(item => item.id === hostID) ?? (initialHostID ? undefined : hosts[0]);
  const groups = host?.capabilities.portGroups ?? [];
  const writable = host?.status === "reachable" && host.capabilities.portGroupManagement;
  const canEditExisting = canManage && host?.capabilities.portGroupLifecycle;
  const title = action === "rename" ? t("Omdøb portgruppe", "Rename port group") :
    action === "remove" ? t("Fjern portgruppe", "Remove port group") : t("Opret portgruppe", "Create port group");
  const sections = [
    { id: "network-overview", label: t("Overblik", "Overview"), icon: "overview" },
    ...(host ? [{ id: "network-local", label: t("Lokale portgrupper og VLAN", "Local port groups and VLANs"), icon: "link" }] : []),
    ...(canManage ? [{id:"network-ipam",label:t("IP-adresser","IP addresses"),icon:"link"}] : []),
    ...(canManage ? [{ id: "network-shared", label: t("Fælles portgrupper", "Shared port groups"), icon: "cluster" }] : []),
    ...(host ? [{ id: "network-uplinks", label: t("Fysiske uplinks", "Physical uplinks"), icon: "host" }] : []),
    ...(host && canMirror ? [{ id: "network-mirrors", label: t("Portspegling", "Port mirroring"), icon: "link" }] : []),
    { id: "network-links", label: t("VXLAN", "VXLAN"), icon: "link" },
    ...(host ? [{ id: "network-topology", label: t("Topologi", "Topology"), icon: "cluster" }] : []),
    ...(host && canManageGateway ? [{ id: "network-management", label: t("Management-gateway", "Management gateway"), icon: "host" }] : []),
  ];
  const activeSection = sections.some(item => item.id === section) ? section : "network-overview";

  function showSection(id: string, focusTarget?: string) {
    setSection(id);
    window.requestAnimationFrame(() => {
      if (id === "network-uplinks") {
        const details = document.getElementById(id)?.querySelector("details");
        if (details) details.open = true;
      }
      if (focusTarget) document.getElementById(focusTarget)?.focus();
    });
  }

  function chooseAction(next?: "rename" | "remove", group?: { vlan: number; name: string }) {
    setAction(next);
    setName(group?.name ?? "");
    setVlan(group ? String(group.vlan) : "");
    setPreview(undefined);
    setFailure(null);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!host || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      if (preview) {
        const job = await api<Job>("/hosts/" + preview.hostId + "/network/port-groups", "POST", {
          id: preview.id, ...preview.plan,
        }, csrf);
        onQueued(job.id);
      } else {
        const id = crypto.randomUUID();
        const plan = await api<PortGroupPreview>("/hosts/" + host.id + "/network/port-groups/preview", "POST", {
          id, name: action === "remove" ? undefined : name.trim(), vlan: Number(vlan), action,
        }, csrf);
        setPreview({ id, hostId: host.id, plan });
      }
    } catch (error) {
      if (error instanceof RequestError && error.code === "port_group_preview_required") setPreview(undefined);
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  const hostPicker = <div className="fields">
    <label>{t("Vært", "Host")}
      <select value={host?.id ?? ""} disabled={busy || !!onReturn} onChange={event => {
        setHostID(event.target.value);
        chooseAction();
        if (activeSection === "network-uplinks") showSection("network-uplinks");
      }}>
        {hosts.map(item => <option key={item.id} value={item.id}>{[item.datacenter,item.cluster,item.name].filter(Boolean).join(" / ")}</option>)}
      </select>
    </label>
  </div>;
  const localPortGroups = host && <div className="inventory-layout">
      <section className="surface">
        <header className="section-heading"><h2>{t("Lokale portgrupper", "Local port groups")}</h2></header>
        {hostPicker}
        {groups.length > 0 ? <div className="table-wrap">
          <table>
            <thead><tr><th scope="col">{t("Portgruppe", "Port group")}</th><th scope="col">VLAN</th>
              {canEditExisting && <th scope="col">{t("Handlinger", "Actions")}</th>}</tr></thead>
            <tbody>{groups.map(group => <tr key={group.vlan}>
              <td>{group.internetSharing ? t("Internetdeling (NAT)", "Internet sharing (NAT)") : group.vlan === 1 ? t("Lokalt gæstenet", "Local guest network") : group.name}</td>
              <td>{group.vlan}</td>
              {canEditExisting && <td>{group.vlan > 1 && !group.internetSharing && <div className="vm-heading-actions">
                <button className="secondary" type="button" disabled={busy || !writable}
                  aria-label={t("Omdøb ", "Rename ") + group.name} onClick={() => chooseAction("rename", group)}>{t("Omdøb", "Rename")}</button>
                <button className="secondary" type="button" disabled={busy || !writable}
                  aria-label={t("Fjern ", "Remove ") + group.name} onClick={() => chooseAction("remove", group)}>{t("Fjern", "Remove")}</button>
              </div>}</td>}
            </tr>)}</tbody>
          </table>
        </div> : <p className="empty">{t("Værten rapporterer ingen tilgængelige portgrupper.", "The host reports no available port groups.")}</p>}
        {host.status !== "reachable" && groups.length > 0 &&
          <p className="empty">{t("Værten er utilgængelig. Sidste observation vises.", "The host is unreachable. The last observation is shown.")}</p>}
      </section>
      {canManage && <form className="surface detail" onSubmit={submit}>
        <header className="section-heading"><h2>{title}</h2></header>
        {failure !== null && <p className="error" role="alert">{errorText(failure,t)}</p>}
        {preview ? <>
          <dl className="properties">
            <dt>{t("Vært", "Host")}</dt><dd>{hosts.find(item => item.id === preview.hostId)?.name ?? preview.hostId}</dd>
            <dt>{t("Portgruppe", "Port group")}</dt><dd>{preview.plan.name}</dd>
            {preview.plan.previousName && <><dt>{t("Tidligere navn", "Previous name")}</dt><dd>{preview.plan.previousName}</dd></>}
            <dt>{t("Virtuel switch", "Virtual switch")}</dt><dd>{preview.plan.switch}</dd>
            <dt>VLAN</dt><dd>{preview.plan.vlan}</dd>
          </dl>
          <p className="empty">{preview.plan.action === "remove" ?
            t("Portgruppen fjernes fra værtens inventar og VM-guide.", "The port group is removed from the host inventory and VM wizard.") :
            preview.plan.action === "rename" ?
              t("Det nye navn vises i inventaret og VM-guiden.", "The new name appears in the inventory and VM wizard.") :
              t("Portgruppen bliver tilgængelig i VM-guiden.", "The port group becomes available in the VM wizard.")}</p>
        </> : <fieldset className="fields vm-fields" disabled={busy || !writable}>
          <label className="full">{action === "rename" ? t("Nyt navn", "New name") : t("Navn", "Name")}
            <input id="network-port-group-name" value={name} onChange={event => setName(event.target.value)} required maxLength={80} readOnly={action === "remove"} /></label>
          <label className="full">VLAN<input value={vlan} onChange={event => setVlan(event.target.value)}
            type="number" min={2} max={4094} required readOnly={Boolean(action)} /></label>
        </fieldset>}
        {!writable && <p className="empty">{t("Værten kan ikke ændre portgrupper lige nu.", "The host cannot change port groups right now.")}</p>}
        <div className="vm-form-actions">
          {preview && <button className="secondary" type="button" disabled={busy} onClick={() => {
            setPreview(undefined);
            setFailure(null);
          }}>{t("Tilbage", "Back")}</button>}
          {action && !preview && <button className="secondary" type="button" disabled={busy} onClick={() => chooseAction()}>{t("Annuller", "Cancel")}</button>}
          <button type="submit" className="primary" disabled={busy || !writable}>
            {busy ? t("Arbejder…", "Working…") : preview ? title : t("Forhåndsvis", "Preview")}
          </button>
        </div>
      </form>}
    </div>;

  const noHosts = <div className="surface"><p className="empty">
    {initialHostID ? t("Den valgte vært er utilgængelig.", "The selected host is unavailable.") :
      t("Ingen værter er tilsluttet.", "No hosts are connected.")}
  </p></div>;

  return <>
    <header className="page-heading network-heading">
      <div className="page-heading-identity">
        <span className="page-heading-icon"><span className="symbol symbol-link" aria-hidden="true" /></span>
        <div><h1>{t("Netværksadministration", "Network administration")}</h1>
          <p>{t("Administrer virtuelle netværk, portgrupper og forbindelser mellem værter.", "Manage virtual networks, port groups and connections between hosts.")}</p></div>
      </div>
      <div className="form-actions">
        {!onReturn && canManage && host && <button type="button" className="primary" disabled={busy || !writable}
          onClick={() => { chooseAction(); showSection("network-local", "network-port-group-name"); }}>
          <span className="symbol symbol-add" aria-hidden="true" />{t("Opret portgruppe", "Create port group")}
        </button>}
        {!onReturn && host && <button type="button" className="secondary"
          onClick={() => showSection("network-uplinks", "tab-network-uplinks")}>
          {t("Se fysiske uplinks", "View physical uplinks")}
        </button>}
        {onReturn && <button className="secondary" type="button" autoFocus onClick={onReturn}>
          {t("Tilbage til VM-netværk", "Back to VM network")}
        </button>}
      </div>
    </header>
    {!host && onReturn && noHosts}
    {host && onReturn && <>
      <PageSummary label={t("Netværksoverblik", "Network overview")} items={[
        {label:t("Vært", "Host"), value:host.name, icon:"host"},
        {label:t("Lokale portgrupper", "Local port groups"), value:groups.length, icon:"link"},
        {label:t("Forbindelse", "Connection"), value:host.status === "reachable" ? t("Forbundet", "Reachable") : t("Utilgængelig", "Unreachable"), icon:"pulse"},
      ]} />
      {localPortGroups}
    </>}
    {!onReturn && <>
      <PageTabs label={t("Netværksafsnit", "Networking sections")} active={activeSection} items={sections} onSelect={showSection} />
      {host ? <NetworkOverview editCSRF={editCSRF} onQueued={onQueued} hostID={host.id} pickHost={id=>{setHostID(id); chooseAction();}}
        openVM={openVM} openLinks={()=>showSection("network-links","tab-network-links")} hosts={hosts} resources={resources} canReadMetrics={canReadMetrics} locale={language} t={t}
        activeSection={activeSection} recentJobs={recentJobs}
        openPortGroups={() => showSection("network-local", "tab-network-local")}
        openUplinks={id => {
          if (id !== host.id) { setHostID(id); chooseAction(); }
          showSection("network-uplinks", "tab-network-uplinks");
        }} /> : <PageTabPanel id="network-overview" active={activeSection}>{noHosts}</PageTabPanel>}
      {host && <PageTabPanel id="network-local" active={activeSection}>{localPortGroups}</PageTabPanel>}
      {canManage && <PageTabPanel id="network-ipam" active={activeSection}>
        {activeSection==="network-ipam" && <Addresses hosts={hosts} csrf={csrf} t={t}/>}
      </PageTabPanel>}
      {canManage && <PageTabPanel id="network-shared" active={activeSection}>
        <SharedPortGroups hosts={hosts} csrf={csrf} t={t} onQueued={onQueued} />
      </PageTabPanel>}
      {host && <PageTabPanel id="network-uplinks" active={activeSection}>
        <div className="network-overview">
          <section className="surface">{hostPicker}</section>
          <GuestUplinks key={host.id} host={host} active={activeSection === "network-uplinks"}
            csrf={canManage ? csrf : undefined} t={t} onQueued={onQueued} />
          {canManageGateway && <SharedManagementLAN key={host.id} host={host} active={activeSection === "network-uplinks"}
            csrf={csrf} t={t} onChanged={onInventoryChanged}
            openPortGroups={canManage && writable ? () => showSection("network-local", "tab-network-local") : undefined} />}
        </div>
      </PageTabPanel>}
      {host && canMirror && <PageTabPanel id="network-mirrors" active={activeSection}>
        <div className="network-overview">
          <section className="surface">{hostPicker}</section>
          <PortMirroring key={host.id} host={host} resources={resources} active={activeSection === "network-mirrors"} csrf={csrf} t={t} />
        </div>
      </PageTabPanel>}
      <PageTabPanel id="network-links" active={activeSection}>
        <VXLANConnections hosts={hosts} csrf={csrf} t={t} onQueued={onQueued} canManage={canManage} />
      </PageTabPanel>
      {host && canManageGateway && <PageTabPanel id="network-management" active={activeSection}>
        <div className="network-overview">
          <section className="surface">{hostPicker}</section>
          <ManagementGateway key={host.id} host={host} csrf={csrf} t={t} />
        </div>
      </PageTabPanel>}
    </>}
  </>;
}
