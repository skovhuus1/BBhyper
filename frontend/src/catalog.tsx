import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type CatalogImage, type CatalogSnapshot, type Host, type ISOJob } from "./api";
import { errorText, type Translate } from "./i18n";
import { WindowsMedia } from "./windows-media";
import { ISOStoreField } from "./iso-store-field";

type Selection = { id: string; imageId: string };

export function CatalogImports({ hosts, initialHost, csrf, t, onQueued, onUpload }: {
  hosts: Host[];
  initialHost: string;
  csrf?: string;
  t: Translate;
  onQueued: (id: string) => void;
  onUpload: () => void;
}) {
  const [data, setData] = useState<CatalogSnapshot | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [sourceError, setSourceError] = useState<unknown>(null);
  const [hostChoice, setHostChoice] = useState(initialHost);
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [windows, setWindows] = useState(false);
  const pending = useRef<{ host: string; items: Selection[]; mibPerSecond?: number; storageId?: string } | null>(null);
  const inFlight = useRef(false);
  const hostID = hosts.some(host => host.id === hostChoice) ? hostChoice : hosts[0]?.id ?? "";
  const host = hosts.find(item => item.id === hostID);
  const verificationError = data?.images.filter(image => selected.includes(image.id))
    .map(image => catalogHostError(image, host)).find(Boolean);

  useEffect(() => {
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const catalog = await api<CatalogSnapshot>("/media/catalog");
        if (active) {
          setData(catalog);
          setSelected(ids => ids.filter(id => catalog.images.some(image => image.id === id)));
          setSourceError(null);
        }
      } catch (failure) {
        if (active) setSourceError(failure);
      } finally {
        if (active) timer = setTimeout(read, 15_000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(timer); };
  }, []);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (inFlight.current) return;
    if (!pending.current) {
      if (!hostID || selected.length < 1 || selected.length > 30 || verificationError) return;
      const inputs = new FormData(event.currentTarget);
      pending.current = {
        host: hostID,
        items: selected.map(imageId => ({ id: crypto.randomUUID(), imageId })),
        mibPerSecond: Number(inputs.get("rate")) || undefined,
        storageId: String(inputs.get("iso-storage") ?? "") || undefined,
      };
    }
    inFlight.current = true;
    setSaving(true);
    setError(null);
    try {
      const job = pending.current;
      const response = await api<ISOJob[]>("/hosts/" + job.host + "/isos/catalog", "POST",
        { items: job.items, mibPerSecond: job.mibPerSecond, storageId: job.storageId }, csrf);
      onQueued(response[0]?.id ?? "");
    } catch (failure) {
      if (failure instanceof RequestError && failure.status < 500) pending.current = null;
      setError(failure);
    } finally {
      inFlight.current = false;
      setSaving(false);
    }
  }

  const filter = query.trim().toLowerCase();
  const images = data?.images.filter(image => [image.product, image.series, image.version, image.filename, image.cpuProfile ?? ""]
    .some(value => value.toLowerCase().includes(filter))) ?? [];
  const disabled = saving || pending.current !== null;
  const lastGood = data?.sources.filter(source => source.verifiedAt).length ?? 0;
  return <section className="surface" aria-labelledby="os-catalog-title">
    <header className="section-heading">
      <h2 id="os-catalog-title">{t("Vælg installationsmedier", "Choose installation media")}</h2>
      {data?.windows?.length ? <div className="vm-heading-actions" aria-label={t("Katalogkilde", "Catalog source")}>
        <button type="button" className="filter" disabled={saving} aria-pressed={!windows} onClick={() => setWindows(false)}>{t("Direkte download", "Direct download")}</button>
        <button type="button" className="filter" disabled={saving} aria-pressed={windows} onClick={() => setWindows(true)}>Microsoft Windows</button>
      </div> : null}
    </header>
    {sourceError !== null && <p className="error" role="alert">{errorText(sourceError,t)}</p>}
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
    {data && lastGood > 0 && data.sources.some(source => source.stale) &&
      <p className="empty">{t("Nogle kilder afventer en opdatering. Tidligere fundne udgaver kan stadig vælges.", "Some sources are awaiting refresh. Previously listed releases can still be selected.")}</p>}
    {windows ? <WindowsMedia offers={data?.windows ?? []} hosts={hosts} initialHost={hostID} csrf={csrf} t={t}
      onQueued={onQueued} onUpload={onUpload} /> : <form onSubmit={submit}>
      <fieldset className="fields vm-fields" disabled={disabled}>
        <label>{t("Destinationsvært", "Destination host")}<select name="host" required value={hostID} onChange={event => setHostChoice(event.target.value)}>
          <option value="" disabled>{t("Vælg en vært", "Choose a host")}</option>
          {hosts.map(host => <option key={host.id} value={host.id}>{[host.datacenter, host.cluster, host.name].filter(Boolean).join(" / ")}</option>)}
        </select></label>
        <ISOStoreField key={hostID} host={host} t={t} />
        <label>{t("Hastighed pr. download (MiB/s)", "Speed per download (MiB/s)")}<input type="number" name="rate" min={0} max={10000} placeholder={t("Ubegrænset", "Unlimited")} /></label>
        <label className="full">{t("Søg i OS-kataloget", "Search the OS catalog")}
          <input type="search" value={query} onChange={event => setQuery(event.target.value)} />
        </label>
      </fieldset>
      <div className="table-wrap">
        <table className="catalog-table">
          <thead><tr>
            <th scope="col">{t("Vælg", "Select")}</th><th scope="col">{t("Operativsystem", "Operating system")}</th>
            <th scope="col">{t("Størrelse", "Size")}</th><th scope="col">Support</th>
          </tr></thead>
          <tbody>{images.map(image => <CatalogRow key={image.id} image={image} checked={selected.includes(image.id)}
            disabled={disabled || (selected.length >= 30 && !selected.includes(image.id))} t={t}
            update={checked => setSelected(ids => checked ? [...ids, image.id] : ids.filter(id => id !== image.id))} />)}</tbody>
        </table>
      </div>
      {!images.length && <p className="empty">{data?.images.length ? t("Ingen udgaver matcher søgningen.", "No releases match the search.") :
        t("Der er ingen tilgængelige katalogmedier lige nu. Du kan bruge Manuel URL.", "No catalog images are available yet. You can use Custom URL.")}</p>}
      <div className="vm-form-actions catalog-actions">
        {host && verificationError && <p role="status">{errorText(new RequestError(409, verificationError), t)}</p>}
        <button type="submit" className="primary" disabled={saving || (!pending.current && (!selected.length || !hostID || Boolean(verificationError)))}>
          {saving ? t("Gemmer…", "Submitting…") : pending.current ? t("Gentag anmodning", "Retry request") :
            t(`Hent valgte medier (${selected.length})`, `Download selected images (${selected.length})`)}
        </button>
        <small>{t("Gemmes permanent på den valgte vært.", "Saved permanently on the selected host.")}</small>
      </div>
    </form>}
  </section>;
}

export function catalogImageName(image: CatalogImage, t: Translate) {
  const format = {
    dvd: "DVD", disc: "Disc 1", netinst: t("Netinstallation", "Network installer"), live: "Live ISO", minimal: "Minimal",
    offline: t("Offlineinstallation", "Offline installer"), "gnome-live": "GNOME Live", "kde-live": "KDE Live",
    "xfce-live": "Xfce Live", rescue: t("Redningsmedie", "Rescue media"),
    cinnamon: "Cinnamon", "cinnamon-edge": "Cinnamon Edge", mate: "MATE", xfce: "Xfce",
    standard: "Standard", extended: "Extended", virt: "Virtual", xen: "Xen",
  };
  const name = image.product + " " + image.version + (image.lts ? " LTS" : "");
  return [name, image.format && format[image.format], image.cpuProfile].filter(Boolean).join(" · ");
}

export function catalogHostError(image: CatalogImage, host?: Host) {
  if (image.sha512 && !host?.capabilities.isoSha512) return "iso_sha512_unavailable";
  if (image.signatureOnHost) {
    const signers = host?.capabilities.isoPublisherSigners;
    const supportsSigner = signers?.length ? signers.includes(image.signer) : image.family === "alpine";
    if (!host?.capabilities.isoPublisherSignature || !supportsSigner) return "iso_signature_unavailable";
  }
}

function CatalogRow({ image, checked, disabled, update, t }: {
  image: CatalogImage; checked: boolean; disabled: boolean; update: (checked: boolean) => void; t: Translate;
}) {
  const language = t("da-DK","en-GB");
  const amount = new Intl.NumberFormat(language, { maximumFractionDigits: 2 });
  function formatDate(value: string) {
    const day = value.length === 10;
    const date = new Date(value + (day ? "T00:00:00Z" : "-01T00:00:00Z"));
    return Number.isNaN(date.getTime()) ? "" : new Intl.DateTimeFormat(language, {
      day: day ? "numeric" : undefined, month: "short", year: "numeric", timeZone: "UTC",
    }).format(date);
  }
  const until = formatDate(image.standardUntil);
  const endOfLife = formatDate(image.endOfLife ?? "");
  const today = new Date().toISOString();
  const standard = image.standardUntil.length === 10 ? today.slice(0, 10) < image.standardUntil : today.slice(0, 7) <= image.standardUntil;
  const title = catalogImageName(image, t);
  return <tr>
    <td><input type="checkbox" checked={checked} disabled={disabled} onChange={event => update(event.target.checked)}
      aria-label={(image.format ? title : image.product + " " + image.version) + " " + image.architecture} /></td>
    <td><details>
      <summary><strong>{title}</strong> · {image.architecture}</summary>
      <dl className="catalog-properties">
        <dt>{t("Kilde", "Source")}</dt><dd><a href={image.url} target="_blank" rel="noreferrer">{new URL(image.url).hostname}</a></dd>
        <dt>SHA-256</dt><dd className="mono digest">{image.sha256}</dd>
        {image.sha512 && <><dt>SHA-512</dt><dd className="mono digest">{image.sha512}</dd></>}
        <dt>{t("Kontrol", "Verification")}</dt><dd>{image.signatureOnHost
          ? t("Værten verificerer udgiverens ISO-signatur efter download", "The host verifies the publisher’s ISO signature after download")
          : image.signer ? (image.sha512
          ? t("SHA-512 signeret af udgiveren", "SHA-512 signed by the publisher")
          : t("SHA-256 signeret af udgiveren", "SHA-256 signed by the publisher"))
          : t("Checksum fra den officielle HTTPS-kilde", "Checksum from the official HTTPS source")}</dd>
        {image.signer && <><dt>{t("Signaturnøgle", "Signing key")}</dt><dd className="mono digest">{image.signer}</dd></>}
        <dt>{t("Forslag til VM", "Suggested VM")}</dt>
        <dd>{image.resources.vcpus} vCPU · {image.resources.memoryMiB} MiB RAM · {image.resources.diskGiB} GiB</dd>
        {endOfLife && image.endOfLife !== image.standardUntil && <><dt>{t("Aktiv support til", "Active support until")}</dt><dd>{until}</dd></>}
        {image.unattended && <><dt>{t("Udgiverens installationsmetode", "Publisher installation method")}</dt><dd>{image.unattended}</dd></>}
      </dl>
    </details></td>
    <td>{image.bytes ? amount.format(image.bytes / 2 ** 30) + " GiB" : "—"}</td>
    <td>{image.rolling ? <a href={image.supportPage} target="_blank" rel="noreferrer">{t("Rullende udgivelse", "Rolling release")}</a> : endOfLife ? <>
      {image.supportScope === "main" ? t("Hovedpakker", "Main packages") :
        image.supportScope === "main and community" ? t("Hoved- og fællesskabspakker", "Main and community packages") :
        standard ? t("Aktiv support", "Active support") : t("Sikkerhedsvedligeholdelse", "Security maintenance")}
      <small><a href={image.supportPage} target="_blank" rel="noreferrer">
        {image.supportScope ? t("Hovedpakker til ", "Main packages until ") : t("Support til ", "Support until ")}{endOfLife}
      </a></small>
    </> : until ? <>{until}<small>{standard ? t("Under standardsupport", "In standard support") : t("Efter standardsupport", "Past standard support")}</small></> :
      <a href={image.supportPage} target="_blank" rel="noreferrer">{t("Udgiverens livscyklus", "Publisher lifecycle")}</a>}</td>
  </tr>;
}
