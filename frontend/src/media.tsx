import { useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type ISOJob, type ISOURLRequest } from "./api";
import { errorText, type Translate } from "./i18n";
import { CatalogImports } from "./catalog";
import { ISOUpload } from "./iso-upload";
import { ISOURLAuthFields, readISOURLAuth } from "./iso-url-auth";
import { ISOBrowser } from "./iso-library";
import { ISOStoreField } from "./iso-store-field";

type Input = ISOURLRequest & { id: string; mibPerSecond?: number };

type MediaProps = {
  hosts: Host[];
  initialHost: string;
  canImport: boolean;
  canDelete: boolean;
  csrf?: string;
  t: Translate;
  onQueued: (jobID: string) => void;
};

export function MediaImports(props: MediaProps) {
  const { t, canImport } = props;
  const [view, setView] = useState<"catalog" | "url" | "upload" | "library">(canImport ? "catalog" : "library");
  const imports = { ...props, hosts: props.hosts.filter(host => host.capabilities.isoImport) };
  return <>
    <header className="page-heading">
      <div><h1>{t("Installationsmedier", "Installation media")}</h1>
        <p>{t("Officielle ISO-kilder og dine egne installationsmedier.", "Official ISO sources and your own installation media.")}</p></div>
    </header>
    <div className="platform-context media-context" role="group" aria-label={t("Installationskilde", "Installation source")}>
        {canImport && <>
          <button type="button" className="filter" aria-pressed={view === "catalog"} onClick={() => setView("catalog")}>{t("OS-katalog", "OS catalog")}</button>
          <button type="button" className="filter" aria-pressed={view === "url"} onClick={() => setView("url")}>{t("Manuel URL", "Custom URL")}</button>
          <button type="button" className="filter" aria-pressed={view === "upload"} onClick={() => setView("upload")}>{t("Upload ISO", "Upload ISO")}</button>
        </>}
        <button type="button" className="filter" aria-pressed={view === "library"} onClick={() => setView("library")}>{t("ISO-bibliotek", "ISO library")}</button>
    </div>
    {canImport && view === "catalog" && <CatalogImports {...imports} onUpload={() => setView("upload")} />}
    {canImport && view === "url" && <URLImports {...imports} />}
    {canImport && view === "upload" && <UploadImports {...imports} />}
    {(!canImport || view === "library") && <LibraryMedia {...props} hosts={props.hosts.filter(host => host.capabilities.isoLibrary)} />}
  </>;
}

function LibraryMedia({ hosts, initialHost, csrf, t, canDelete, onQueued }: MediaProps) {
  const initial = hosts.find(host => host.id === initialHost);
  const [siteID, setSiteID] = useState(initial?.datacenterId ?? "");
  const [clusterID, setClusterID] = useState(initial?.clusterId ?? "");
  const [hostID, setHostID] = useState(initial?.id ?? "");
  const sites = new Map(hosts.map(host => [host.datacenterId, host.datacenter]));
  const site = sites.has(siteID) ? siteID : sites.keys().next().value;
  const inSite = hosts.filter(host => host.datacenterId === site);
  const clusters = new Map(inSite.map(host => [host.clusterId ?? "", host.cluster ?? t("Uden klynge", "No cluster")]));
  const cluster = clusters.has(clusterID) ? clusterID : clusters.keys().next().value;
  const available = inSite.filter(host => (host.clusterId ?? "") === cluster);
  const host = available.find(item => item.id === hostID) ?? available[0];
  if (!host) return <p className="empty">{t("Ingen tilsluttede værter har en ISO-lagerbrowser.", "No connected host has an ISO storage browser.")}</p>;
  return <section className="surface" aria-label={t("ISO-bibliotek", "ISO library")}>
    <div className="fields vm-fields">
      <label>{t("Datacenter", "Datacenter")}<select value={site} onChange={event => {
        setSiteID(event.target.value);
        setClusterID("");
        setHostID("");
      }}>
        {[...sites].map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </select></label>
      <label>{t("Klynge", "Cluster")}<select value={cluster} onChange={event => {
        setClusterID(event.target.value);
        setHostID("");
      }}>
        {[...clusters].map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </select></label>
      <label>{t("Vært", "Host")}<select value={host.id} onChange={event => setHostID(event.target.value)}>
        {available.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>
      {csrf && <ISOBrowser key={host.id} host={host} csrf={csrf} t={t}
        library={{ canHide: canDelete, canDelete: canDelete && !!host.capabilities.isoDelete, onQueued }} />}
    </div>
  </section>;
}

function UploadImports({ hosts, initialHost, csrf, t }: MediaProps) {
  const supported = hosts.filter(host => host.capabilities.isoUpload);
  const [hostID, setHostID] = useState(() => supported.some(host => host.id === initialHost) ? initialHost : supported[0]?.id ?? "");
  const target = supported.find(host => host.id === hostID);
  if (!supported.length) return <p className="empty">{t("Ingen tilsluttede værter understøtter ISO-upload.", "No connected hosts support ISO upload.")}</p>;
  return <section className="surface">
    <div className="fields">
      <label>{t("Destinationsvært", "Destination host")}<select value={target?.id ?? ""} onChange={event => setHostID(event.target.value)}>
        <option value="" disabled>{t("Vælg en vært", "Choose a host")}</option>
        {supported.map(host => <option key={host.id} value={host.id}>{[host.datacenter, host.cluster, host.name].filter(Boolean).join(" / ")}</option>)}
      </select></label>
      {target && csrf && <ISOUpload key={target.id} hostID={target.id} host={target} csrf={csrf} t={t} />}
    </div>
  </section>;
}

function URLImports({ hosts, initialHost, csrf, t, onQueued }: MediaProps) {
  const [hostID, setHostID] = useState(initialHost || hosts[0]?.id || "");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const pending = useRef<{ host: string; items: Input[] } | null>(null);
  const busy = useRef(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy.current) return;
    const form = event.currentTarget;
    setError(null);
    if (!pending.current) {
      const inputs = new FormData(form);
      const auth = readISOURLAuth(inputs);
      const storageId = String(inputs.get("iso-storage") ?? "") || undefined;
      const rate = Number(inputs.get("rate"));
      const lines = String(inputs.get("sources") ?? "").trim().split(/\r?\n/).map(line => line.trim()).filter(Boolean);
      const items: Input[] = [];
      let origin: string | undefined;
      for (const line of lines) {
        const [url, ...fields] = line.split(/\s+/);
        const parsed = URL.canParse(url) ? new URL(url) : undefined;
        const sha256 = fields.find(value => /^[0-9a-f]{64}$/i.test(value));
        const name = fields.find(value => value.toLowerCase().endsWith(".iso"));
        if (parsed?.protocol !== "https:" || parsed.username || parsed.password || fields.length !== Number(Boolean(name)) + Number(Boolean(sha256))) {
          setError(new RequestError(400,"invalid_iso"));
          return;
        }
        if (auth && origin && parsed.origin !== origin) {
          setError(new RequestError(400, "iso_auth_batch_origin"));
          return;
        }
        origin = parsed.origin;
        items.push({ id: crypto.randomUUID(), url, name, sha256, auth, storageId, mibPerSecond: rate || undefined });
      }
      if (items.length < 1 || items.length > 30 || !hostID) {
        setError(new RequestError(400,"invalid_iso"));
        return;
      }
      pending.current = { host: hostID, items };
    }

    busy.current = true;
    setSaving(true);
    try {
      const submitted = pending.current;
      const jobs = await api<ISOJob[]>("/hosts/" + submitted.host + "/isos", "POST", { items: submitted.items }, csrf);
      pending.current = null;
      form.reset();
      onQueued(jobs[0]?.id ?? "");
    } catch (failure) {
      if (failure instanceof RequestError && failure.status < 500) pending.current = null;
      setError(failure);
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return <section className="surface" aria-labelledby="job-download-heading">
      <header className="section-heading"><h2 id="job-download-heading">{t("Hent ISO’er til en vært", "Download ISOs to a host")}</h2></header>
      {!hosts.length && <p className="empty">{t("Ingen tilsluttede værter har et ISO-lager til import.", "No connected host has an ISO store available for imports.")}</p>}
      {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
      <form onSubmit={submit}>
        <fieldset className="fields vm-fields" disabled={saving || pending.current !== null || !hosts.length}>
          <label>{t("Destinationsvært", "Destination host")}<select name="host" required value={hostID} onChange={event => setHostID(event.target.value)}>
            <option value="" disabled>{t("Vælg en vært", "Choose a host")}</option>
            {hosts.map(host => <option key={host.id} value={host.id}>{[host.datacenter,host.cluster,host.name].filter(Boolean).join(" / ")}</option>)}
          </select></label>
          <ISOStoreField key={hostID} host={hosts.find(host => host.id === hostID)} t={t} />
          <label>{t("Hastighed pr. download (MiB/s)", "Speed per download (MiB/s)")}<input type="number" name="rate" min={0} max={10000} placeholder={t("Ubegrænset", "Unlimited")} /></label>
          <label className="full">{t("Downloadadresser", "Download URLs")}
            <textarea name="sources" rows={6} required aria-describedby="iso-input-help" spellCheck={false} />
          </label>
          <small className="full" id="iso-input-help">{t(
            "Én HTTPS-adresse pr. linje. Tilføj eventuelt SHA256 og filnavn adskilt af mellemrum. Medierne gemmes permanent på den valgte vært.",
            "Enter one HTTPS URL per line. Optionally add a SHA256 and filename separated by spaces. The selected host stores the media permanently.",
          )}</small>
          {hosts.find(host => host.id === hostID)?.capabilities.isoUrl && <ISOURLAuthFields key={hostID} t={t} />}
        </fieldset>
        <div className="vm-form-actions">
          <button type="submit" className="primary" disabled={saving || (!hostID && !pending.current)}>
            {saving ? t("Gemmer…", "Submitting…") : pending.current ? t("Gentag anmodning", "Retry request") : t("Hent ISO’er", "Download ISOs")}
          </button>
        </div>
      </form>
    </section>;
}
