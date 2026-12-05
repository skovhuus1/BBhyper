import { useEffect, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type Placement = {
  datacenterId: string;
  datacenter: string;
  clusterId?: string;
  cluster?: string;
};

export type ManagedJoinStatus = {
  launchId: string;
  name: string;
  expiresAt: string;
  hostId?: string;
  enrolledAt?: string;
  hostStatus?: string;
};

type PXEJoin = ManagedJoinStatus & {
  systemUuid: string;
  version: string;
  address: string;
  datacenterId: string;
  clusterId?: string;
};

export function managedJoinLabel(join: ManagedJoinStatus, t: Translate) {
  if (join.enrolledAt) return join.hostStatus === "reachable" ? t("Registreret, agent online", "Enrolled, agent online") :
    join.hostId ? t("Registreret, afventer agent", "Enrolled, awaiting agent") : t("Tidligere registreret", "Previously enrolled");
  return Date.parse(join.expiresAt) <= Date.now() ? t("Værtsprofil udløbet", "Host profile expired") :
    t("Afventer værtsregistrering", "Awaiting host registration");
}

export function useManagedHostPlacements(root?: string) {
  const [placements, setPlacements] = useState<Placement[]>();
  const [failure, setFailure] = useState<unknown>(null);
  useEffect(() => {
    if (!root) return;
    const request = new AbortController();
    setPlacements(undefined);
    setFailure(null);
    void api<Placement[]>(root + "/placements", "GET", undefined, undefined, { signal: request.signal })
      .then(items => { if (!request.signal.aborted) setPlacements(items ?? []); })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [root]);
  return { placements, failure };
}

export function ManagedHostPlacementFields({ initial, placements, disabled, t }: {
  initial?: PXEJoin | null; placements?: Placement[]; disabled: boolean; t: Translate;
}) {
  const [datacenter, setDatacenter] = useState(initial?.datacenterId ?? "");
  const [cluster, setCluster] = useState(initial?.clusterId ?? "");
  const datacenters = new Map(placements?.map(place => [place.datacenterId, place.datacenter]));
  const clusters = placements?.filter(place => place.datacenterId === datacenter && place.clusterId);
  return <>
    <label>{t("Værtsnavn", "Host name")}<input name="name" required maxLength={160} disabled={disabled} defaultValue={initial?.name} /></label>
    <label>{t("Management-IPv4", "Management IPv4 address")}
      <input name="address" required maxLength={15} inputMode="decimal" placeholder="192.0.2.10" disabled={disabled} defaultValue={initial?.address} />
    </label>
    <label>{t("Datacenter", "Datacenter")}
      <select name="datacenterId" required value={datacenter} onChange={event => { setDatacenter(event.target.value); setCluster(""); }} disabled={disabled || !placements}>
        <option value="">{t("Vælg datacenter", "Select datacenter")}</option>
        {[...datacenters].map(([id, name]) => <option value={id} key={id}>{name}</option>)}
      </select>
    </label>
    <label>{t("Klynge", "Cluster")}
      <select name="clusterId" disabled={disabled || !datacenter || !placements} value={cluster} onChange={event => setCluster(event.target.value)}>
        <option value="">{t("Uden klynge", "Standalone")}</option>
        {clusters?.map(place => <option value={place.clusterId} key={place.clusterId}>{place.cluster}</option>)}
      </select>
    </label>
  </>;
}

export function ManagedHostProfile({ launch, pxe, csrf, t, onIssued }: {
  launch: string; pxe?: PXEJoin | null; csrf?: string; t: Translate; onIssued: () => void;
}) {
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [delivery, setDelivery] = useState<{ code: string; expiresAt: string }>();
  const [revealCode, setRevealCode] = useState(false);
  const [copied, setCopied] = useState(false);
  const isPXE = pxe !== undefined;
  const root = "/nodes/" + (isPXE ? "pxe" : "bmc");

  const { placements, failure: placementFailure } = useManagedHostPlacements(root);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const input = Object.fromEntries(new FormData(event.currentTarget));
    if (!csrf || busy || !input.datacenterId) return;
    const method = (event.nativeEvent as SubmitEvent).submitter?.getAttribute("value");
    const path = root + (isPXE ? "/registrations/" : "/launches/") + launch;
    const body = isPXE ? { ...input, confirmed: input.confirmed === "on" } : input;
    setBusy(true);
    setFailure(null);
    try {
      if (method !== "download") {
        setDelivery(await api<{ code: string; expiresAt: string }>(path + "/pairing-code", "POST", body, csrf));
        return;
      }
      const profile = await api<object>(path + "/profile", "POST", input, csrf);
      const href = URL.createObjectURL(new Blob([JSON.stringify(profile, null, 2)], { type: "application/json" }));
      const link = document.createElement("a");
      link.href = href;
      link.download = "bbhyper-management-join.json";
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(href), 1000);
      onIssued();
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  if (delivery) {
    async function copyCode(code: string) {
      try {
        await navigator.clipboard.writeText(code);
        setCopied(true);
      } catch {
        setRevealCode(true);
      }
    }
    const expires = new Date(delivery.expiresAt).toLocaleString(t("da-DK", "en-GB"));
    return <div className="bmc-launch-form bmc-check">
      <p>{t("Vælg installation med værtsregistrering i BBHyper-opstartsmenuen. Indsæt koden, når installationsguiden beder om den.",
        "Choose installation with host registration in the BBHyper boot menu. Enter this code when the installer requests it.")}</p>
      <p>{t("Koden udløber", "Code expires")} <strong>{expires}</strong></p>
      {revealCode && <label>{t("Registreringskode", "Registration code")}
        <input readOnly value={delivery.code} onFocus={event => event.currentTarget.select()} autoComplete="off" />
      </label>}
      <div className="form-actions">
        <button type="button" className="primary" onClick={() => void copyCode(delivery.code)}>
          {copied ? t("Kopieret", "Copied") : t("Kopiér kode", "Copy code")}
        </button>
        <button type="button" className="secondary" onClick={() => setRevealCode(current => !current)} aria-expanded={revealCode}>
          {revealCode ? t("Skjul kode", "Hide code") : t("Vis kode", "Show code")}
        </button>
        <button type="button" className="secondary" onClick={onIssued}>{t("Luk", "Close")}</button>
      </div>
    </div>;
  }
  return <form className="bmc-launch-form bmc-check" onSubmit={submit} aria-busy={busy}>
    <p>{t("Brug den samme management-IPv4 i installationsguiden. En ny profil erstatter den tidligere profil til denne opstart.",
      "Use the same management IPv4 address in the installer. Downloading a new profile replaces the prior profile for this startup.")}</p>
    <div className="fields">
      {isPXE && <>
        <label>{t("Fysisk system-UUID", "Physical system UUID")}
          <input name="systemUuid" required minLength={36} maxLength={36} disabled={busy} defaultValue={pxe?.systemUuid} readOnly={!!pxe} spellCheck={false} />
        </label>
        <label>{t("ISO-version", "ISO version")}
          <input name="version" required maxLength={64} disabled={busy} defaultValue={pxe?.version} readOnly={!!pxe} spellCheck={false} />
        </label>
      </>}
      <ManagedHostPlacementFields initial={pxe} placements={placements} disabled={busy} t={t} />
    </div>
    {isPXE && <label className="bmc-approval"><input name="confirmed" type="checkbox" required disabled={busy} />
      {t("Godkend det fysiske system og den signerede ISO-version til netværksinstallation.",
        "Approve the physical system and signed ISO version for network installation.")}</label>}
    <div className="form-actions">
      <button type="submit" value="code" className="primary" disabled={!csrf || !placements?.length || busy}>
        {busy ? t("Klargør profil…", "Preparing profile…") : t("Opret registreringskode", "Create registration code")}
      </button>
      {!isPXE && <button type="submit" value="download" className="secondary" disabled={!csrf || !placements?.length || busy}>
        {t("Hent værtsprofil", "Download host profile")}
      </button>}
    </div>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {placementFailure != null && <p className="error" role="alert">{errorText(placementFailure, t)}</p>}
  </form>;
}

export function PXERegistrationPanel({ csrf, t }: { csrf?: string; t: Translate }) {
  const [registrations, setRegistrations] = useState<PXEJoin[]>();
  const [failure, setFailure] = useState<unknown>(null);
  const [selected, setSelected] = useState<{ id: string; registration: PXEJoin | null }>();
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const items = await api<PXEJoin[]>("/nodes/pxe/registrations", "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setRegistrations(items ?? []);
          setFailure(null);
        }
      } catch (error) {
        if (!request.signal.aborted) setFailure(error);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(() => void read(), 4000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [refresh]);

  return <section className="surface bmc-inspection" aria-label={t("PXE-registrering", "PXE registration")}>
    <header className="section-heading">
      <h2>{t("PXE-registrering", "PXE registration")}</h2>
      <button type="button" className="secondary trailing" onClick={() => setSelected({ id: crypto.randomUUID(), registration: null })}>
        {t("Godkend PXE-vært", "Approve PXE host")}
      </button>
    </header>
    <div className="bmc-launch">
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {selected && <ManagedHostProfile key={selected.id} launch={selected.id} pxe={selected.registration} csrf={csrf} t={t}
        onIssued={() => { setSelected(undefined); setRefresh(value => value + 1); }} />}
      {!!registrations?.length && <ul className="bmc-launches">
        {registrations.map(registration => <li key={registration.launchId} className="bmc-launch-row">
          <div><strong>{registration.name}</strong><small className="digest">{registration.systemUuid}</small></div>
          <div><strong>{managedJoinLabel(registration, t)}</strong><small>{registration.version}</small></div>
          {!registration.enrolledAt && <button type="button" className="secondary"
            onClick={() => setSelected({ id: registration.launchId, registration })}>
            {t("Forny registreringskode", "Renew registration code")}
          </button>}
        </li>)}
      </ul>}
    </div>
  </section>;
}
