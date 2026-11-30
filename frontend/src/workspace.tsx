import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { api, type Connection, type Feature, type Inventory, type Resource, type Session } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

type View = "overview" | "providers" | "requirements";
type Scope = { kind: "all" } | { kind: "datacenter" | "provider"; id: string } |
  { kind: "host"; id: string; providerId: string; node: string };
type Site = { id: string; name: string; connections: Connection[] };
type Change = (path: string, data?: object) => Promise<boolean>;

const all: Scope = { kind: "all" };
const empty: Inventory = { connections: [], resources: [] };
const kinds = [
  ["host", "Værter", "Hosts", "Vært", "Host"],
  ["vm", "VM’er", "VMs", "Virtuel maskine", "Virtual machine"],
  ["container", "Containere", "Containers", "Container", "Container"],
  ["storage", "Lager", "Storage", "Lager", "Storage"],
  ["backup-datastore", "Backuplagre", "Backup stores", "Backuplager", "Backup datastore"],
  ["remote", "PDM-ressourcer", "PDM remotes", "PDM-ressource", "PDM remote"],
] as const;

const statusLabels: Record<string, [string, string]> = {
  reachable: ["Forbundet", "Reachable"], unreachable: ["Utilgængelig", "Unreachable"],
  running: ["Kører", "Running"], stopped: ["Stoppet", "Stopped"], suspended: ["Suspenderet", "Suspended"],
  online: ["Online", "Online"], offline: ["Offline", "Offline"], unknown: ["Ukendt", "Unknown"],
  available: ["Tilgængeligt", "Available"], unavailable: ["Utilgængeligt", "Unavailable"],
};

function kindLabel(resource: Resource, t: Translate) {
  if (resource.isTemplate) return t("Skabelon", "Template");
  const kind = kinds.find(([name]) => name === resource.kind);
  return kind ? t(kind[3], kind[4]) : resource.kind;
}

function formatTime(value: string | null, language: Language, timeOnly = false) {
  if (!value) return "—";
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return "—";
  const locale = language === "da" ? "da-DK" : "en-GB";
  return timeOnly ? date.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" }) :
    date.toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
}

function statusOf(resource: Resource) {
  return resource.stale ? "unknown" : resource.status;
}

function isActive(resource: Resource) {
  return ["online", "running", "available"].includes(statusOf(resource));
}

function scopeIncludesConnection(scope: Scope, connection: Connection) {
  switch (scope.kind) {
    case "all": return true;
    case "datacenter": return scope.id === connection.datacenterId;
    case "provider": return scope.id === connection.id;
    case "host": return scope.providerId === connection.id;
  }
}

function sameScope(scope: Scope, other: Scope) {
  return scope.kind === "all" ? other.kind === "all" : other.kind !== "all" && scope.kind === other.kind && scope.id === other.id;
}

function glyph(name: string) {
  return <span aria-hidden="true" className={"symbol symbol-" + name} />;
}

export function Brand() {
  return <div className="brand"><span className="brand-mark" aria-hidden="true"><i /><i /></span><span>BB<span>hyper</span></span></div>;
}

function Status({ value, t }: { value: string; t: Translate }) {
  const label = statusLabels[value] ? t(...statusLabels[value]) : value;
  return <span className="status" data-state={value}><i aria-hidden="true" />{label}</span>;
}

export function Workspace({ user, csrf, t, language, preferences, onLogout, sessionError }: {
  user: NonNullable<Session["user"]>;
  csrf?: string;
  t: Translate;
  language: Language;
  preferences: ReactNode;
  onLogout: () => Promise<void>;
  sessionError: unknown;
}) {
  const canRead = user.permissions.includes("inventory.read");
  const canManage = user.permissions.includes("connections.manage");
  const canSeeRequirements = user.permissions.includes("features.read");
  const [view, setView] = useState<View>(canRead ? "overview" : "requirements");
  const [data, setData] = useState<Inventory | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState("");
  const [scope, setScope] = useState<Scope>(all);
  const [kind, setKind] = useState("");
  const [query, setQuery] = useState("");
  const [selectedID, setSelectedID] = useState("");
  const [showForm, setShowForm] = useState(false);
  const search = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!canRead) return;
    let active = true;
    api<Inventory>("/inventory").then(result => { if (active) setData(result); })
      .catch(error => { if (active) setFailure(error); });
    return () => { active = false; };
  }, [canRead]);

  useEffect(() => {
    if (!canRead) return;
    function focusSearch(event: KeyboardEvent) {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        search.current?.focus();
      }
    }
    window.addEventListener("keydown", focusSearch);
    return () => window.removeEventListener("keydown", focusSearch);
  }, [canRead]);

  async function change(path: string, input?: object) {
    if (busy) return false;
    setBusy(path);
    setFailure(null);
    let successful = false;
    try {
      await api(path, "POST", input, csrf);
      successful = true;
    } catch (error) {
      setFailure(error);
    } finally {
      try { setData(await api<Inventory>("/inventory")); }
      catch (error) { setFailure((current: unknown) => current ?? error); }
      setBusy("");
    }
    return successful;
  }

  function chooseScope(next: Scope, resourceID = "") {
    setScope(next);
    setView("overview");
    setKind("");
    setQuery("");
    setSelectedID(resourceID);
  }

  function navigate(next: View) {
    setView(next);
    setScope(all);
    setKind("");
    setQuery("");
    setSelectedID("");
    setShowForm(false);
  }

  function connect() {
    navigate("providers");
    setShowForm(true);
  }

  const inventory = data ?? empty;
  const byID = new Map(inventory.connections.map(connection => [connection.id, connection]));
  const sites = new Map<string, Site>();
  const hostsByProvider = new Map<string, Resource[]>();
  const guestsByHost = new Map<string, Resource[]>();
  for (const connection of inventory.connections) {
    let site = sites.get(connection.datacenterId);
    if (!site) {
      site = { id: connection.datacenterId, name: connection.datacenter, connections: [] };
      sites.set(site.id, site);
    }
    site.connections.push(connection);
  }
  for (const resource of inventory.resources) {
    if (resource.kind === "host") {
      const hosts = hostsByProvider.get(resource.providerId) ?? [];
      hosts.push(resource);
      hostsByProvider.set(resource.providerId, hosts);
    }
    if (resource.node && (resource.kind === "vm" || resource.kind === "container")) {
      const key = JSON.stringify([resource.providerId, resource.node]);
      const guests = guestsByHost.get(key) ?? [];
      guests.push(resource);
      guestsByHost.set(key, guests);
    }
  }

  const connections = inventory.connections.filter(connection => scopeIncludesConnection(scope, connection));
  const scopedIDs = new Set(connections.map(connection => connection.id));
  const scoped = inventory.resources.filter(resource => scopedIDs.has(resource.providerId) &&
    (scope.kind !== "host" || resource.id === scope.id || resource.node === scope.node));
  const queryText = query.trim().toLocaleLowerCase(language);
  const filtered = scoped.filter(resource => (!kind || resource.kind === kind) &&
    [resource.name, resource.node, resource.vmid, byID.get(resource.providerId)?.name].some(value =>
      String(value ?? "").toLocaleLowerCase(language).includes(queryText)));
  const selected = filtered.find(resource => resource.id === selectedID) ?? filtered[0];
  const siteCount = new Set(connections.map(connection => connection.datacenterId)).size;
  const clusterCount = new Set(connections.flatMap(connection => connection.clusterId ? [connection.clusterId] : [])).size;
  const scopeName = scope.kind === "all" ? t("Alle datacentre", "All datacenters") :
    scope.kind === "datacenter" ? sites.get(scope.id)?.name :
      scope.kind === "host" ? scope.node : byID.get(scope.id)?.name;
  const mostRecent = connections.reduce<string | null>((latest, item) =>
    item.lastContact && (!latest || Date.parse(item.lastContact) > Date.parse(latest)) ? item.lastContact : latest, null);
  const reachable = inventory.connections.filter(connection => connection.status === "reachable").length;
  const currentScope = view === "overview" ? scope : undefined;

  return <div className="shell">
    <header className="global-bar">
      <Brand />
      {canRead && <label className="global-search">
        {glyph("search")}
        <input ref={search} type="search" aria-label={t("Søg i hele infrastrukturen", "Search all infrastructure")}
          placeholder={t("Søg navn, VM-ID eller vært", "Search name, VM ID or host")} value={query} onChange={event => {
            setQuery(event.target.value);
            setScope(all);
            setKind("");
            setView("overview");
          }} />
        <kbd aria-hidden="true">Ctrl K</kbd>
      </label>}
      <div className="header-account">
        {preferences}
        <details className="account">
          <summary aria-label={t("Konto", "Account")} title={user.email}>
            <span className="avatar" aria-hidden="true">{user.email.slice(0, 2).toUpperCase()}</span>
            <span className="account-name">{user.email.split("@")[0]}</span><span className="caret" aria-hidden="true">⌄</span>
          </summary>
          <div className="account-menu"><span>{user.email}</span><button type="button" className="secondary" onClick={onLogout}>{t("Log ud", "Sign out")}</button></div>
        </details>
      </div>
    </header>
    <div className="app-body">
      <aside className="rail">
        <nav className="workspaces" aria-label={t("Arbejdsområder", "Workspaces")}>
          {canRead && <button className="nav-item" aria-current={view === "overview" ? "page" : undefined} onClick={() => navigate("overview")}>{glyph("overview")}{t("Driftsoverblik", "Operations overview")}</button>}
          {canRead && <button className="nav-item" aria-current={view === "providers" ? "page" : undefined} onClick={() => navigate("providers")}>{glyph("link")}{t("Forbindelser", "Connections")}</button>}
          {canSeeRequirements && <button className="nav-item" aria-current={view === "requirements" ? "page" : undefined} onClick={() => navigate("requirements")}>{glyph("list")}{t("Kravregister", "Requirements")}</button>}
        </nav>
        {canRead && <div className="rail-inventory">
          <h2>{t("Inventar", "Inventory")}</h2>
          <nav className="tree" aria-label={t("Ressourcetræ", "Resource tree")}>
            <button type="button" className="tree-select tree-root" aria-current={currentScope?.kind === "all" && !selectedID ? "true" : undefined} onClick={() => chooseScope(all)}>
              {glyph("overview")}<span>{t("Alle datacentre", "All datacenters")}</span>
            </button>
            {[...sites.values()].map(site => {
              const siteScope: Scope = { kind: "datacenter", id: site.id };
              return <TreeBranch key={site.id} title={site.name} icon="site" initialOpen active={currentScope && sameScope(currentScope,siteScope)} onSelect={() => chooseScope(siteScope)} t={t}>
                {site.connections.map(connection => {
                  const providerScope: Scope = { kind: "provider", id: connection.id };
                  const hosts = hostsByProvider.get(connection.id) ?? [];
                  return <TreeBranch key={connection.id} title={connection.cluster ?? connection.name} icon={connection.cluster ? "cluster" : "link"} initialOpen active={currentScope && sameScope(currentScope,providerScope)} onSelect={() => chooseScope(providerScope)} t={t}>
                    {hosts.length ? hosts.map(host => {
                      const node = host.node || host.name;
                      const hostScope: Scope = { kind: "host", id: host.id, providerId: connection.id, node };
                      const guests = guestsByHost.get(JSON.stringify([connection.id, node])) ?? [];
                      return <TreeBranch key={host.id} title={host.name} icon="host" active={currentScope && sameScope(currentScope,hostScope) && selectedID === host.id}
                        onSelect={() => chooseScope(hostScope,host.id)} t={t}>
                        {guests.length ? guests.map(guest =>
                          <button key={guest.id} className="tree-select tree-leaf" aria-current={view === "overview" && selected?.id === guest.id ? "true" : undefined}
                            title={guest.name} onClick={() => chooseScope(hostScope,guest.id)}>{glyph(guest.kind)}<span>{guest.name}</span></button>) : null}
                      </TreeBranch>;
                    }) : null}
                  </TreeBranch>;
                })}
              </TreeBranch>;
            })}
          </nav>
        </div>}
        {canRead && <div className="rail-foot" role="status">
          <i className="connection-dot" data-state={reachable === inventory.connections.length && reachable > 0 ? "reachable" : "unknown"} aria-hidden="true" />
          {data ? t(reachable + "/" + inventory.connections.length + " forbindelser tilgængelige", reachable + "/" + inventory.connections.length + " connections reachable") : t("Inventar: ikke indlæst", "Inventory: not loaded")}
        </div>}
      </aside>
      <main className="workspace">
        {sessionError !== null && <p role="alert" className="error">{errorText(sessionError,t)}</p>}
        {failure !== null && <p role="alert" className="error">{errorText(failure,t)}</p>}
        {view === "overview" && canRead ? <>
          <header className="page-heading">
            <div><p className="breadcrumb">{t("Infrastruktur", "Infrastructure")} <span aria-hidden="true">/</span> {scopeName ?? "—"}</p><h1>{t("Driftsoverblik", "Operations overview")}</h1></div>
            {canManage && <button type="button" className="primary" onClick={connect}><span aria-hidden="true">+</span> {t("Tilslut server", "Connect server")}</button>}
          </header>
          <div className="scope-summary">
            <span>{siteCount} {t(siteCount === 1 ? "datacenter" : "datacentre", siteCount === 1 ? "datacenter" : "datacenters")}</span>
            <span>{clusterCount} {t(clusterCount === 1 ? "klynge" : "klynger", clusterCount === 1 ? "cluster" : "clusters")}</span>
            {mostRecent && <span className="latest">{t("Seneste kontakt", "Last contact")} <strong>{formatTime(mostRecent,language,true)}</strong></span>}
          </div>
          <div className="metrics" aria-label={t("Ressourcestatus", "Resource status")}>
            {kinds.slice(0,4).map(([id, da, en]) =>
              <Metric key={id} id={id} title={t(da,en)} resources={scoped.filter(resource => resource.kind === id && !resource.isTemplate)}
                available={connections.length > 0} pressed={kind === id} onSelect={() => setKind(kind === id ? "" : id)} t={t} />)}
          </div>
          <div className="inventory-layout">
            <section className="surface" aria-label={t("Ressourcer", "Resources")}>
              <header className="section-heading"><h2>{t("Ressourcer", "Resources")}</h2><span className="counter">{filtered.length}</span></header>
              <div className="filters" aria-label={t("Ressourcetyper", "Resource types")}>
                <button className="filter" type="button" aria-pressed={kind === ""} onClick={() => setKind("")}>{t("Alle", "All")}</button>
                {kinds.map(([id, da, en]) => <button key={id} className="filter" type="button" aria-pressed={kind === id} onClick={() => setKind(id)}>{t(da,en)}</button>)}
              </div>
              <div className="table-wrap">
                <table className="resource-table">
                  <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Placering", "Location")}</th><th scope="col">Status</th></tr></thead>
                  <tbody>{filtered.map(resource => {
                    const connection = byID.get(resource.providerId);
                    return <tr key={resource.id} data-selected={resource.id === selected?.id}>
                      <td><button className="resource-link" type="button" aria-pressed={resource.id === selected?.id} onClick={() => setSelectedID(resource.id)}>
                        <span className="resource-icon">{glyph(resource.kind)}</span>
                        <span><strong>{resource.name}</strong><small>{kindLabel(resource,t)}{resource.vmid !== undefined && " · " + resource.vmid}</small></span>
                      </button></td>
                      <td>{resource.node || connection?.cluster || connection?.name || "—"}<small>{connection?.datacenter}</small></td>
                      <td><Status value={statusOf(resource)} t={t} /></td>
                    </tr>;
                  })}</tbody>
                </table>
              </div>
              {!filtered.length && <p className="empty">{data ? t("Ingen ressourcer matcher visningen.", "No resources match this view.") : t("Ingen ressourcer indlæst.", "No resources loaded.")}</p>}
            </section>
            <ResourceDetails resource={selected} connection={selected && byID.get(selected.providerId)} t={t} language={language} onConnection={id => {
              navigate("providers");
              setScope({ kind: "provider", id });
            }} />
          </div>
        </> : view === "providers" && canRead ?
          <Connections connections={connections} loaded={data !== null} canManage={canManage} showForm={showForm} setShowForm={setShowForm} busy={busy} change={change}
            clearScope={scope.kind === "all" ? undefined : () => setScope(all)} t={t} language={language} /> :
          canSeeRequirements ? <Requirements t={t} /> : <p>{t("Din rolle har ingen arbejdsområder.", "Your role has no workspaces.")}</p>}
      </main>
    </div>
  </div>;
}

function TreeBranch({ title, icon, initialOpen = false, active, onSelect, children, t }: {
  title: string; icon: string; initialOpen?: boolean; active?: boolean;
  onSelect: () => void; children: ReactNode; t: Translate;
}) {
  const [open, setOpen] = useState(initialOpen);
  return <div className="tree-branch">
    <div className="tree-row" data-active={active || undefined}>
      {children ? <button className="tree-toggle" type="button" aria-expanded={open}
        aria-label={(open ? t("Fold sammen", "Collapse") : t("Fold ud", "Expand")) + " " + title} onClick={() => setOpen(!open)}>{open ? "▾" : "▸"}</button> :
        <span className="tree-toggle" aria-hidden="true" />}
      <button type="button" className="tree-select" title={title} aria-current={active ? "true" : undefined} onClick={onSelect}>{glyph(icon)}<span>{title}</span></button>
    </div>
    {children && open && <div className="tree-children">{children}</div>}
  </div>;
}

function Metric({ id, title, resources, available, pressed, onSelect, t }: {
  id: string; title: string; resources: Resource[]; available: boolean; pressed: boolean; onSelect: () => void; t: Translate;
}) {
  const active = resources.filter(isActive).length;
  const uncertain = resources.filter(resource => statusOf(resource) === "unknown").length;
  const inactive = resources.length - active - uncertain;
  const activeText = id === "host" ? active + " online" : id === "storage" ?
    t(active + (active === 1 ? " tilgængeligt" : " tilgængelige"), active + " available") : t(active + " kører", active + " running");
  const explanation = [
    activeText,
    inactive ? t(inactive + " øvrige", inactive + " other") : "",
    uncertain ? t(uncertain + " ukendte", uncertain + " unknown") : "",
  ].filter(Boolean).join(" · ");
  return <button type="button" className="metric surface" aria-pressed={pressed} onClick={onSelect}>
    <span className="metric-top">{glyph(id)}<span>{title}</span></span>
    <strong>{available ? resources.length : "—"}</strong>
    <span className="metric-bar" aria-hidden="true">
      {active > 0 && <i className="metric-active" style={{ flex: active }} />}
      {inactive > 0 && <i className="metric-inactive" style={{ flex: inactive }} />}
      {uncertain > 0 && <i className="metric-unknown" style={{ flex: uncertain }} />}
    </span>
    <small>{available ? explanation : t("Afventer forbindelse", "Awaiting connection")}</small>
  </button>;
}

function ResourceDetails({ resource, connection, t, language, onConnection }: {
  resource?: Resource; connection?: Connection; t: Translate; language: Language; onConnection: (id: string) => void;
}) {
  if (!resource) return <aside className="surface detail" aria-label={t("Detaljer", "Details")}>
    <header className="section-heading"><h2>{t("Detaljer", "Details")}</h2></header>
    <p className="empty">{t("Vælg en ressource i inventaret.", "Choose a resource in the inventory.")}</p>
  </aside>;
  const units = (bytes: number) => new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 1 }).format(bytes / 2 ** 30) + " GiB";
  const utilization: { label: string; value: number; capacity: number; text: string }[] = [];
  if (!resource.stale && resource.cpuFraction !== undefined) {
    utilization.push({ label: "CPU", value: resource.cpuFraction, capacity: 1, text: Math.round(resource.cpuFraction * 100) + " %" });
  }
  if (!resource.stale && resource.memoryBytes !== undefined && resource.totalMemory && resource.totalMemory > 0) {
    utilization.push({ label: "RAM", value: resource.memoryBytes, capacity: resource.totalMemory, text: units(resource.memoryBytes) + " / " + units(resource.totalMemory) });
  }
  if (!resource.stale && resource.diskBytes !== undefined && resource.totalDisk && resource.totalDisk > 0) {
    utilization.push({ label: t("Lager", "Storage"), value: resource.diskBytes, capacity: resource.totalDisk, text: units(resource.diskBytes) + " / " + units(resource.totalDisk) });
  }
  return <aside className="surface detail" aria-label={t("Detaljer", "Details")} aria-live="polite">
    <header className="section-heading"><h2>{t("Detaljer", "Details")}</h2></header>
    <div className="detail-object">
      <span className="resource-icon large">{glyph(resource.kind)}</span>
      <div><small>{kindLabel(resource,t)}</small><h3>{resource.name}</h3></div>
    </div>
    <div className="detail-status"><Status value={statusOf(resource)} t={t} /></div>
    <dl className="properties">
      {resource.vmid !== undefined && <><dt>VM-ID</dt><dd className="mono">{resource.vmid}</dd></>}
      {resource.node && <><dt>{t("Vært", "Host")}</dt><dd>{resource.node}</dd></>}
      {connection && <><dt>{t("Datacenter", "Datacenter")}</dt><dd>{connection.datacenter}</dd></>}
      {connection?.cluster && <><dt>{t("Klynge", "Cluster")}</dt><dd>{connection.cluster}</dd></>}
      <dt>{t("Observeret", "Observed")}</dt><dd>{formatTime(resource.observedAt,language)}</dd>
    </dl>
    {resource.stale && <p className="stale">{t("Forbindelsen er utilgængelig. Tilstanden er ukendt.", "The connection is unavailable. State is unknown.")}</p>}
    {utilization.length > 0 && <div className="utilization">
      <h3>{t("Senest målt", "Last measured")}</h3>
      {utilization.map(({label,value,capacity,text}) => <div key={label}>
        <div className="utilization-label"><strong>{label}</strong><span>{text}</span></div>
        <progress aria-label={label} value={Math.max(0,Math.min(value,capacity))} max={capacity} />
      </div>)}
    </div>}
    {connection && <footer className="detail-footer"><button className="secondary" onClick={() => onConnection(connection.id)}>{t("Se forbindelse", "View connection")} <span aria-hidden="true">↗</span></button></footer>}
  </aside>;
}

function Connections({ connections, loaded, canManage, showForm, setShowForm, busy, change, clearScope, t, language }: {
  connections: Connection[]; loaded: boolean; canManage: boolean; showForm: boolean; setShowForm: (v: boolean) => void;
  busy: string; change: Change; clearScope?: () => void; t: Translate; language: Language;
}) {
  async function addConnection(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = event.currentTarget;
    if (await change("/connections", Object.fromEntries(new FormData(form)))) {
      form.reset();
      setShowForm(false);
      clearScope?.();
    }
  }
  return <>
    <header className="page-heading">
      <div><p className="breadcrumb">{t("Infrastruktur", "Infrastructure")}</p><h1>{t("Forbindelser", "Connections")}</h1></div>
      {canManage && <button type="button" className="primary" onClick={() => setShowForm(!showForm)}>{showForm ? t("Luk", "Close") : t("Tilslut server", "Connect server")}</button>}
    </header>
    {showForm && canManage && <form className="surface connection-form" onSubmit={addConnection}>
      <header className="section-heading"><h2>{t("Serveroplysninger", "Server details")}</h2></header>
      <div className="fields">
        <label>{t("Navn", "Name")}<input name="name" required maxLength={160} /></label>
        <label>{t("Datacenter", "Datacenter")}<input name="datacenter" required maxLength={160} /></label>
        <label>{t("Type", "Type")}<select name="kind"><option value="pve">Proxmox VE</option><option value="pdm">Proxmox Datacenter Manager</option><option value="pbs">Proxmox Backup Server</option></select></label>
        <label>{t("HTTPS-adresse", "HTTPS address")}<input name="endpoint" type="url" required placeholder="https://pve.example.net:8006" /></label>
        <label>{t("API-token-ID", "API token ID")}<input name="tokenId" required autoComplete="off" /></label>
        <label>{t("Tokenhemmelighed", "Token secret")}<input name="tokenSecret" type="password" required autoComplete="off" /></label>
        <label className="full">{t("Lokal CA i PEM-format (valgfri)", "Local PEM CA (optional)")}<textarea name="ca" rows={3} /></label>
        <div className="form-actions full"><button className="primary" disabled={Boolean(busy)}>{busy === "/connections" ? t("Validerer…", "Validating…") : t("Validér og tilslut", "Validate and connect")}</button></div>
      </div>
    </form>}
    <section className="surface">
      <header className="section-heading">
        <h2>{t("Registrerede servere", "Registered servers")}</h2><span className="counter">{connections.length}</span>
        {clearScope && <button className="secondary trailing" type="button" onClick={clearScope}>{t("Vis alle forbindelser", "Show all connections")}</button>}
      </header>
      <div className="table-wrap"><table>
        <thead><tr>{[t("Server", "Server"), t("Datacenter", "Datacenter"), t("Type", "Type"), "Version", "Status", t("Seneste kontakt", "Last contact"), ...(canManage ? [t("Handling", "Action")] : [])].map(label => <th key={label} scope="col">{label}</th>)}</tr></thead>
        <tbody>{connections.map(connection => <tr key={connection.id}>
          <td><strong>{connection.name}</strong><small>{connection.endpoint}</small></td>
          <td>{connection.datacenter}</td><td>{connection.kind.toUpperCase()}</td><td>{connection.version || "—"}</td>
          <td><Status value={connection.status} t={t} /></td><td>{formatTime(connection.lastContact,language)}</td>
          {canManage && <td><button className="secondary" disabled={Boolean(busy)} onClick={() => change("/connections/" + connection.id + "/refresh")}>{busy.endsWith(connection.id + "/refresh") ? t("Opdaterer…", "Refreshing…") : t("Opdatér", "Refresh")}</button></td>}
        </tr>)}</tbody>
      </table></div>
      {!connections.length && <p className="empty">{loaded ? t("Ingen servere er tilsluttet.", "No servers are connected.") : t("Ingen forbindelser indlæst.", "No connections loaded.")}</p>}
    </section>
  </>;
}

function Requirements({ t }: { t: Translate }) {
  const [entries, setEntries] = useState<Feature[] | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [query, setQuery] = useState("");
  useEffect(() => {
    let active = true;
    api<{features: Feature[]}>("/features").then(value => { if (active) setEntries(value.features); })
      .catch(failure => { if (active) setError(failure); });
    return () => { active = false; };
  }, []);
  const filtered = entries?.filter(feature => [feature.id, feature.name, feature.status].some(value => value.toLowerCase().includes(query.trim().toLowerCase())));
  return <>
    <header className="page-heading"><div><p className="breadcrumb">{t("Produktkrav", "Product requirements")}</p><h1>{t("Kravregister", "Requirements")}</h1></div></header>
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
    <section className="surface">
      <div className="filters"><label>{t("Søg i kravregistret", "Search requirements")}<input type="search" value={query} onChange={event => setQuery(event.target.value)} /></label></div>
      <div className="table-wrap">
        <table>
          <thead><tr><th scope="col">ID</th><th scope="col">{t("Krav", "Requirement")}</th><th scope="col">Status</th><th scope="col">Test</th></tr></thead>
          <tbody>{filtered?.map(feature => <tr key={feature.id}><td className="mono">{feature.id}</td>
            <td><details><summary>{feature.name}</summary><p>{feature.requirement}</p><small>{feature.dependencies.join(" · ")}</small></details></td>
            <td>{feature.status}{feature.deliveryTrack === "R&D" && <small>R&amp;D</small>}</td><td>{feature.testStatus}</td>
          </tr>)}</tbody>
        </table>
      </div>
      {!filtered?.length && <p className="empty">{entries ? t("Ingen matchende krav.", "No matching requirements.") : t("Kravregistret er endnu ikke indlæst.", "Requirements are not yet loaded.")}</p>}
    </section>
  </>;
}
