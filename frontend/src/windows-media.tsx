import { useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type ISOJob, type WindowsOffer } from "./api";
import { errorText, type Translate } from "./i18n";
import { ISOStoreField } from "./iso-store-field";

type Request = { id: string; offerId: string; language: string; url: string; storageId?: string };

export function WindowsMedia({ offers, hosts, initialHost, csrf, t, onQueued, onUpload }: {
  offers: WindowsOffer[];
  hosts: Host[];
  initialHost: string;
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
  onUpload: () => void;
}) {
  const [product, setProduct] = useState("Windows 11");
  const [language, setLanguage] = useState("");
  const [hostChoice, setHostChoice] = useState(initialHost);
  const [address, setAddress] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const pending = useRef<{ host: string; request: Request } | undefined>(undefined);
  const busy = useRef(false);
  const supported = hosts.filter(host => host.capabilities.isoUrl);
  const host = supported.find(item => item.id === hostChoice) ?? supported[0];
  const offer = offers.find(item => item.product === product) ?? offers[0];
  const selected = offer?.languages.find(item => item.name === language);
  const today = new Date().toISOString().slice(0, 10);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!host || !offer?.id || !selected || !address.trim() || busy.current) return;
    const url = address.trim();
    const storageId = String(new FormData(event.currentTarget).get("iso-storage") ?? "") || undefined;
    const previous = pending.current;
    const request = previous?.host === host.id && previous.request.offerId === offer.id &&
      previous.request.language === selected.name && previous.request.url === url && previous.request.storageId === storageId ? previous.request :
      { id: crypto.randomUUID(), offerId: offer.id, language: selected.name, url, storageId };
    pending.current = { host: host.id, request };
    busy.current = true;
    setSaving(true);
    setError(null);
    try {
      const jobs = await api<ISOJob[]>("/hosts/" + host.id + "/isos/windows", "POST", request, csrf);
      setAddress("");
      pending.current = undefined;
      onQueued(jobs[0]?.id ?? "");
    } catch (failure) {
      if (failure instanceof RequestError && failure.status < 500) pending.current = undefined;
      setError(failure);
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  if (!offer) return <p className="empty">{t("Kataloget henter Microsofts udgivelsesdata.", "The catalog is loading Microsoft release data.")}</p>;
  return <form onSubmit={submit}>
    {error !== null && <p className="error" role="alert">{errorText(error, t)}</p>}
    <fieldset className="fields vm-fields" disabled={saving}>
      <label>{t("Windows-udgave", "Windows edition")}<select value={offer.product} onChange={event => {
        setProduct(event.target.value);
        setLanguage("");
        setAddress("");
        setError(null);
      }}>
        {offers.map(item => <option key={item.product} value={item.product}>
          {[item.product, item.product.endsWith(item.version ?? "") ? "" : item.version].filter(Boolean).join(" ")}
        </option>)}
      </select></label>
      <label>{t("Destinationsvært", "Destination host")}<select value={host?.id ?? ""} onChange={event => setHostChoice(event.target.value)}>
        {!host && <option value="">{t("Ingen vært med HTTPS-import", "No host with HTTPS import")}</option>}
        {supported.map(item => <option key={item.id} value={item.id}>{[item.datacenter, item.cluster, item.name].filter(Boolean).join(" / ")}</option>)}
      </select></label>
      <ISOStoreField key={host?.id} host={host} t={t} />
      <p className="field-note full">
        <a href={offer.downloadPage} target="_blank" rel="noreferrer">{t("Åbn Microsofts ISO-download", "Open Microsoft ISO download")}</a>
        {" · "}{offer.evaluation
          ? t("Registrér evalueringen hos Microsoft, og kopiér ISO-linket til det valgte sprog.", "Register for evaluation with Microsoft and copy the ISO link for the selected language.")
          : t("Vælg samme sprog hos Microsoft, og kopiér 64-bit-linket. Linket udløber efter 24 timer.",
              "Choose the same language at Microsoft and copy the 64-bit link. The link expires after 24 hours.")}
      </p>
      {offer.endOfLife && <p className="field-note full">
        <a href={offer.supportPage} target="_blank" rel="noreferrer">
          {offer.endOfLife <= today ? t("Standardopdateringer sluttede ", "Standard updates ended ") :
            offer.supportUntil && offer.supportUntil < today ? t("Udvidet support til ", "Extended support until ") :
              t("Opdateringer til ", "Updates until ")}
          {offer.endOfLife}
        </a>
        {offer.supportUntil && offer.supportUntil >= today && " · " + t("Standardsupport til ", "Mainstream support until ") + offer.supportUntil}
      </p>}
      {offer.requiresTpm && <p className="field-note full">{t("Windows 11 kræver UEFI med Secure Boot-understøttelse og TPM 2.0.", "Windows 11 requires UEFI with Secure Boot support and TPM 2.0.")}</p>}
      <p className="field-note full">{t("VM-forslag", "Suggested VM")} · {offer.resources.vcpus} vCPU · {offer.resources.memoryMiB} MiB RAM · {offer.resources.diskGiB} GiB</p>
      {offer.evaluation && <p className="field-note full">{t("Microsofts evalueringsudgave gælder i 180 dage.", "Microsoft’s evaluation edition lasts 180 days.")}</p>}
      {!offer.id && <p className="field-note full">{t("Sprog og kontroloplysninger afventer Microsofts katalog. Du kan hente ISO’en hos Microsoft og uploade den.", "Language and verification details are awaiting Microsoft’s catalog. You can download the ISO from Microsoft and upload it.")}</p>}
      <label>{t("Sprog på ISO’en", "ISO language")}<select required value={selected?.name ?? ""} disabled={!offer.id} onChange={event => {
        setLanguage(event.target.value);
        setAddress("");
      }}>
        <option value="" disabled>{t("Vælg sprog", "Choose language")}</option>
        {offer.languages.map(item => <option key={item.name} value={item.name}>{item.name}</option>)}
      </select></label>
      <label className="full">{t("Microsofts ISO-link", "Microsoft ISO link")}
        <input type="url" required maxLength={4096} value={address} disabled={!selected} autoComplete="off" onChange={event => setAddress(event.target.value)} />
      </label>
      {selected && <p className="field-note full">
        {selected.sha256 ? t("BBHyper bruger Microsofts SHA-256 for det valgte sprog.",
          "BBHyper uses Microsoft’s SHA-256 for the selected language.") :
          t("BBHyper kontrollerer det officielle link og beregner filens SHA-256.", "BBHyper checks the official link and computes the file’s SHA-256.")}
      </p>}
    </fieldset>
    <div className="vm-form-actions catalog-actions">
      <button className="primary" type="submit" disabled={!host || !offer.id || !selected || !address.trim() || saving}>
        {saving ? t("Klargør download…", "Preparing download…") : t("Hent ISO til værten", "Download ISO to host")}
      </button>
      <button className="secondary" type="button" onClick={onUpload} disabled={saving}>{t("Upload en ISO-fil", "Upload an ISO file")}</button>
    </div>
  </form>;
}
