import { useEffect, useRef, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";
import { ManagedHostPlacementFields, ManagedHostProfile, managedJoinLabel, useManagedHostPlacements, type ManagedJoinStatus } from "./managed-host-profile";

type LaunchStatus = "queued" | "running" | "started" | "failed" | "needs_check" | "closed";
type Launch = {
  id: string;
  origin: string;
  system: string;
  uuid: string;
  slot: string;
  registrationSlot?: string;
  version: string;
  status: LaunchStatus;
  reason?: string;
  powerState?: string;
  powerRequestedAt?: string;
  createdAt: string;
};
type Media = { id: string; version: string; sha256: string; registrationMedia?: boolean };
type Summary = { media?: Media; launches: Launch[]; joins?: ManagedJoinStatus[] };

export type InspectedTarget = {
  origin: string;
  system: string;
  uuid: string;
  username: string;
  certificate: string;
  canSetBootOnce: boolean;
  slots: { path: string; canInsert: boolean; inserted?: boolean }[];
  registrationSlots?: { path: string }[];
};

const launchesPath = "/nodes/bmc/launches";

export function BMCLaunchPanel({ target, csrf, t, onQueued }: {
  target?: InspectedTarget; csrf?: string; t: Translate; onQueued: () => void;
}) {
  const [summary, setSummary] = useState<Summary>();
  const [failure, setFailure] = useState<unknown>(null);
  const [refresh, setRefresh] = useState(0);
  const [checking, setChecking] = useState<string>();
  const [issuing, setIssuing] = useState<string>();

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const next = await api<Summary>(launchesPath, "GET", undefined, undefined, { signal: controller.signal });
        if (!controller.signal.aborted) {
          setSummary(next);
          setFailure(null);
        }
      } catch (error) {
        if (!controller.signal.aborted) setFailure(error);
      } finally {
        if (!controller.signal.aborted) timer = setTimeout(() => { void read(); }, 3500);
      }
    }
    void read();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [refresh]);

  function record(launch: Launch) {
    setSummary(previous => previous && {
      ...previous, launches: [launch, ...previous.launches.filter(current => current.id !== launch.id)],
    });
    setRefresh(value => value + 1);
  }

  const active = summary?.launches.some(launch => launch.uuid === target?.uuid &&
    (launch.status === "queued" || launch.status === "running" || launch.status === "needs_check"));
  const statusLabels: Record<LaunchStatus, string> = {
    queued: t("I kø", "Queued"), running: t("Klargør opstart", "Preparing boot"),
    started: t("Tænding bekræftet", "Power-on confirmed"), failed: t("Fejlet", "Failed"),
    needs_check: t("Strømstatus skal kontrolleres", "Power state needs a check"), closed: t("Afsluttet efter kontrol", "Closed after check"),
  };
  const powerLabels: Record<string, string> = {
    Off: t("Slukket", "Off"), On: t("Tændt", "On"), PoweringOn: t("Tænder", "Powering on"),
    PoweringOff: t("Slukker", "Powering off"), Paused: t("Pause", "Paused"),
  };
  const reasons: Record<string, string> = {
    target_unverified: t("BMC’en kunne ikke bekræfte den fysiske identitet.", "The BMC could not confirm the physical identity."),
    target_not_ready: t("Værten eller den valgte medieplads var ikke klar til optisk engangsopstart.", "The host or selected media slot was not ready for one-time optical boot."),
    media_unavailable: t("Det signerede installationsmedie er utilgængeligt eller ændret.", "The signed installer media is unavailable or changed."),
    media_unverified: t("ISO-filen over HTTPS kunne ikke verificeres mod det signerede manifest.", "The ISO over HTTPS could not be verified against the signed manifest."),
    media_not_mounted: t("BMC’en kunne ikke bekræfte den skrivebeskyttede montering.", "The BMC could not confirm a read-only mount."),
    registration_media_unavailable: t("Registreringsdisken kunne ikke klargøres.", "The registration disk could not be prepared."),
    registration_media_not_mounted: t("BMC’en kunne ikke montere registreringsdisken skrivebeskyttet via HTTPS.", "The BMC could not mount the registration disk read-only over HTTPS."),
    boot_not_confirmed: t("BMC’en kunne ikke bekræfte det optiske engangsvalg.", "The BMC could not confirm the one-time optical boot setting."),
    power_not_requested: t("Tændkommandoen kunne ikke klargøres. Kontrollér BMC’ens strømfunktion.", "The power-on request could not be prepared. Check the BMC power capability."),
    power_unconfirmed: t("Tændforsøget er registreret. Læs strømstatus igen med BMC-kontoen.", "The power-on attempt was recorded. Read the power state again with the BMC account."),
    credentials_expired: t("De midlertidige BMC-oplysninger udløb. Kontrollér værten igen før en ny opstart.", "The temporary BMC credentials expired. Inspect the host again before another launch."),
  };
  return <section className="bmc-launch" aria-label={t("Installation fra BMC", "BMC installer")}>
    <h3>{t("Installation fra BMC", "BMC installer")}</h3>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {summary && !summary.media && <p>{t("Klargør et signeret installationsmedie på managementserveren.", "Configure signed installer media on the management server.")}</p>}
    {summary?.media && !target && <p>{t("Kontrollér den fysiske vært ovenfor for at starte installationsguiden.", "Inspect the physical host above to start the installer.")}</p>}
    {target && active && <p>{t("Værten har allerede en åben opstartsopgave.", "The host already has an open startup request.")}</p>}
    {target && summary?.media && !active && (target.canSetBootOnce
      ? <StartForm key={target.uuid + summary.media.id} target={target} media={summary.media} csrf={csrf} t={t}
        onResult={launch => { record(launch); onQueued(); }} />
      : <p>{t("Optisk engangsopstart kræver en slukket vært, der understøtter funktionen.", "One-time optical boot requires a powered-off host with that capability.")}</p>)}
    {!!summary?.launches.length && <ul className="bmc-launches" aria-label={t("BMC-opstartsopgaver", "BMC startup requests")}>
      {summary.launches.map(launch => {
        const join = summary.joins?.find(item => item.launchId === launch.id);
        const canIssue = !launch.registrationSlot && !join?.enrolledAt && launch.status !== "failed" && launch.status !== "closed";
        return <li key={launch.id}>
        <div className="bmc-launch-row">
          <div><strong>{launch.origin}</strong><small className="digest">{launch.uuid}</small></div>
          <div>
            <strong>{launch.status === "running" && launch.powerRequestedAt
              ? t("Afventer strømstatus", "Waiting for power state") : statusLabels[launch.status]}</strong>
            <small>{launch.version} · {new Date(launch.createdAt).toLocaleString(t("da-DK", "en-GB"), { dateStyle: "medium", timeStyle: "short" })}</small>
          </div>
          {launch.status === "needs_check" && <button type="button" className="secondary" aria-expanded={checking === launch.id}
            onClick={() => setChecking(checking === launch.id ? undefined : launch.id)}>{t("Kontrollér opstart", "Check startup")}</button>}
        </div>
        {launch.powerState && <p>{t("Senest bekræftede strømstatus", "Last confirmed power state")} <strong>{powerLabels[launch.powerState] ?? launch.powerState}</strong></p>}
        {launch.reason && <p>{reasons[launch.reason]}</p>}
        {launch.status === "started" && !join?.enrolledAt && <p>{launch.registrationSlot
          ? t("Registreringsdisken er monteret. Vælg installation med værtsregistrering i opstartsmenuen.", "The registration disk is mounted. Choose installation with host registration in the boot menu.")
          : t("Fortsæt i værtens installationskonsol.", "Continue in the host's installer console.")}</p>}
        {join && <p>{join.enrolledAt && <>{join.name} · </>}<strong>{managedJoinLabel(join, t)}</strong></p>}
        {canIssue && <button className="secondary" type="button" aria-expanded={issuing === launch.id}
          onClick={() => setIssuing(issuing === launch.id ? undefined : launch.id)}>
          {t("Klargør værtsregistrering", "Prepare host registration")}
        </button>}
        {canIssue && issuing === launch.id && <ManagedHostProfile launch={launch.id} csrf={csrf} t={t}
          onIssued={() => { setIssuing(undefined); setRefresh(value => value + 1); }} />}
        {launch.status === "needs_check" && checking === launch.id &&
          <CheckForm launch={launch} target={target?.uuid === launch.uuid ? target : undefined} csrf={csrf} t={t} onResult={record} />}
        </li>;
      })}
    </ul>}
  </section>;
}

function StartForm({ target, media, csrf, t, onResult }: {
  target: InspectedTarget; media: Media; csrf?: string; t: Translate; onResult: (launch: Launch) => void;
}) {
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [registrationSlot, setRegistrationSlot] = useState("");
  const pending = useRef<{ selection: string; id: string }>(undefined);
  const slots = target.slots.filter(slot => slot.canInsert || slot.inserted);
  const registrationSlots = media.registrationMedia ? target.registrationSlots ?? [] : [];
  const { placements, failure: placementFailure } = useManagedHostPlacements(registrationSlot ? "/nodes/bmc" : undefined);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!csrf || busy) return;
    const data = new FormData(event.currentTarget);
    const slot = String(data.get("slot") ?? "");
    const confirmed = data.get("confirmed") === "on";
    if (!confirmed || !slot) return;
    const registration = registrationSlot ? {
      slot: registrationSlot, name: String(data.get("name") ?? ""), address: String(data.get("address") ?? ""),
      datacenterId: String(data.get("datacenterId") ?? ""), clusterId: String(data.get("clusterId") ?? ""),
    } : undefined;
    if (registration && !registration.datacenterId) return;
    const selection = JSON.stringify({ slot, registration });
    if (pending.current?.selection !== selection) pending.current = { selection, id: crypto.randomUUID() };
    const password = event.currentTarget.elements.namedItem("launchPassword");
    if (password instanceof HTMLInputElement) password.value = "";
    setBusy(true);
    setFailure(null);
    try {
      const { origin, uuid, system, username, certificate } = target;
      const launch = await api<Launch>(launchesPath, "POST", {
        id: pending.current.id, origin, uuid, system, slot, manifestId: media.id, confirmed, username,
        certificate, password: String(data.get("launchPassword") ?? ""), registration,
      }, csrf);
      onResult(launch);
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }
  if (!slots.length) return <p>{t("BMC’en har ingen optisk plads til monteringen.", "The BMC has no optical slot for the mount.")}</p>;
  return <form className="bmc-launch-form" onSubmit={submit} aria-busy={busy}>
    <p>{t("Signeret installations-ISO", "Signed installer ISO")} <strong>{media.version}</strong></p>
    <div className="fields">
      <label>{t("Optisk medieplads", "Optical media slot")}
        <select required name="slot" defaultValue={slots.length === 1 ? slots[0].path : ""} disabled={busy}>
          <option value="">{t("Vælg en medieplads", "Select a media slot")}</option>
          {slots.map(slot => <option value={slot.path} key={slot.path}>{slot.path}</option>)}
        </select>
      </label>
      <label>{t("Bekræft BMC-adgangskode", "Confirm BMC password")}
        <input name="launchPassword" type="password" autoComplete="off" maxLength={4096} required disabled={busy} />
      </label>
      {registrationSlots.length > 0 && <label className="full">{t("Automatisk værtsregistrering", "Automatic host registration")}
        <select value={registrationSlot} onChange={event => setRegistrationSlot(event.target.value)} disabled={busy}>
          <option value="">{t("Brug en registreringskode i guiden", "Use a registration code in the installer")}</option>
          {registrationSlots.map(slot => <option value={slot.path} key={slot.path}>{slot.path}</option>)}
        </select>
      </label>}
      {registrationSlot && <>
        <p className="full">{t("Vælg installation med værtsregistrering ved opstart og brug samme management-IPv4 i guiden.",
          "Choose installation with host registration at boot and use the same management IPv4 address in the installer.")}</p>
        <ManagedHostPlacementFields placements={placements} disabled={busy} t={t} />
      </>}
    </div>
    <label className="bmc-approval"><input name="confirmed" type="checkbox" required disabled={busy} />
      <span>{t("Montér ISO’en og tænd den kontrollerede vært én gang.", "Mount the ISO and power on the inspected host once.")}</span>
    </label>
    <button type="submit" className="primary" disabled={!csrf || busy || (!!registrationSlot && !placements?.length)}>{busy
      ? t("Registrerer…", "Submitting…") : t("Start installationsguiden", "Start the installer")}</button>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {registrationSlot && placementFailure != null && <p className="error" role="alert">{errorText(placementFailure, t)}</p>}
  </form>;
}

function CheckForm({ launch, target, csrf, t, onResult }: {
  launch: Launch; target?: InspectedTarget; csrf?: string; t: Translate; onResult: (launch: Launch) => void;
}) {
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const mayClose = launch.powerState === "Off" && !!launch.powerRequestedAt &&
    Date.now() - Date.parse(launch.powerRequestedAt) >= 120_000;
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!csrf || busy) return;
    const form = event.currentTarget;
    const fields = Object.fromEntries(new FormData(form));
    const password = form.elements.namedItem("password");
    if (password instanceof HTMLInputElement) password.value = "";
    const close = fields.close === "on";
    delete fields.close;
    setBusy(true);
    setFailure(null);
    try {
      onResult(await api<Launch>(launchesPath + "/" + launch.id + "/check", "POST", { ...fields, close }, csrf));
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }
  return <form className="bmc-launch-form bmc-check" onSubmit={submit} aria-busy={busy}>
    <div className="fields">
      <label>{t("BMC-brugernavn", "BMC username")}
        <input name="username" required maxLength={128} defaultValue={target?.username} disabled={busy} />
      </label>
      <label>{t("BMC-adgangskode", "BMC password")}
        <input name="password" type="password" autoComplete="off" maxLength={4096} required disabled={busy} />
      </label>
      <label className="full">{t("Det samme betroede TLS-certifikat i PEM-format", "The same trusted TLS certificate in PEM format")}
        <textarea name="certificate" rows={3} maxLength={128 * 1024} defaultValue={target?.certificate} required disabled={busy} />
      </label>
    </div>
    {mayClose && <label className="bmc-approval"><input name="close" type="checkbox" disabled={busy} />
      <span>{t("Jeg har kontrolleret værten fysisk. Afslut forsøget, hvis BMC’en bekræfter, at den er slukket.",
        "I checked the host physically. Close this attempt if the BMC confirms it is off.")}</span>
    </label>}
    <button type="submit" className="primary" disabled={!csrf || busy}>{t("Læs strømstatus", "Read power state")}</button>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </form>;
}
