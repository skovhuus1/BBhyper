import { useEffect, useRef, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";
import { BMCLaunchPanel, type InspectedTarget } from "./node-bmc-launch";

type BMCInspection = {
  system: string;
  uuid: string;
  powerState: string;
  manufacturer?: string;
  model?: string;
  serialNumber?: string;
  canSetBootOnce: boolean;
  slots: { path: string; inserted?: boolean; writeProtected?: boolean; canInsert: boolean }[];
  registrationSlots?: { path: string }[];
};

export default function NodeBMCInspection({ canLaunch, csrf, t }: { canLaunch: boolean; csrf?: string; t: Translate }) {
  const [report, setReport] = useState<BMCInspection>();
  const [target, setTarget] = useState<InspectedTarget>();
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const request = useRef<AbortController>(undefined);
  useEffect(() => () => request.current?.abort(), []);

  async function inspect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !csrf) return;
    const form = event.currentTarget;
    const data = new FormData(form);
    const origin = String(data.get("origin") ?? "");
    const username = String(data.get("username") ?? "");
    const certificate = String(data.get("certificate") ?? "");
    const fields = Object.fromEntries(data);
    const password = form.elements.namedItem("password");
    if (password instanceof HTMLInputElement) password.value = "";
    const controller = new AbortController();
    request.current?.abort();
    request.current = controller;
    setBusy(true);
    setReport(undefined);
    setTarget(undefined);
    setFailure(null);
    try {
      const observed = await api<BMCInspection>("/nodes/bmc/inspect", "POST", fields, csrf, { signal: controller.signal });
      if (!controller.signal.aborted) {
        setReport(observed);
        setTarget({ ...observed, origin, username, certificate });
      }
    } catch (error) {
      if (!controller.signal.aborted) setFailure(error);
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  const yes = t("Ja", "Yes");
  const no = t("Nej", "No");
  const unknown = t("Ukendt", "Unknown");
  const powerLabels: Record<string, string> = {
    Off: t("Slukket", "Off"), On: t("Tændt", "On"), Paused: t("Pause", "Paused"),
    PoweringOn: t("Tænder", "Powering on"), PoweringOff: t("Slukker", "Powering off"),
  };
  return <section className="surface bmc-inspection" aria-label={t("Kontrollér BMC", "Inspect BMC")}>
    <header className="section-heading"><h2>{t("Kontrollér BMC", "Inspect BMC")}</h2></header>
    <form className="connection-form" onSubmit={inspect} aria-busy={busy} onChange={() => { setReport(undefined); setTarget(undefined); }}>
      <div className="fields">
        <label>{t("BMC’ens HTTPS-adresse", "BMC HTTPS address")}
          <input name="origin" type="url" required maxLength={1024} placeholder="https://bmc.example.net" disabled={busy} /></label>
        <label>{t("Redfish-systemsti", "Redfish system path")}
          <input name="system" required maxLength={256} placeholder="/redfish/v1/Systems/1" disabled={busy} /></label>
        <label>{t("Fysisk system-UUID", "Physical system UUID")}
          <input name="uuid" required maxLength={36} minLength={36} spellCheck={false} disabled={busy} /></label>
        <label>{t("BMC-brugernavn", "BMC username")}
          <input name="username" required maxLength={128} autoComplete="off" disabled={busy} /></label>
        <label>{t("BMC-adgangskode", "BMC password")}
          <input name="password" type="password" required maxLength={4096} autoComplete="off" disabled={busy} /></label>
        <label className="full">{t("Betroet TLS-certifikat i PEM-format", "Trusted TLS certificate in PEM format")}
          <textarea name="certificate" required maxLength={128 * 1024} rows={4} spellCheck={false} disabled={busy} /></label>
      </div>
      <div className="form-actions">
        <button type="submit" className="primary" disabled={!csrf || busy}>
          {busy ? t("Kontrollerer…", "Inspecting…") : t("Læs BMC-status", "Read BMC status")}
        </button>
      </div>
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    </form>
    {report && <div role="status">
      <dl className="properties">
        <dt>{t("Strømstatus", "Power state")}</dt><dd>{powerLabels[report.powerState] ?? unknown}</dd>
        <dt>{t("Redfish-systemsti", "Redfish system path")}</dt><dd className="digest">{report.system}</dd>
        <dt>{t("System-UUID", "System UUID")}</dt><dd className="digest">{report.uuid}</dd>
        {(report.manufacturer || report.model) && <><dt>{t("Hardware", "Hardware")}</dt>
          <dd>{[report.manufacturer, report.model].filter(Boolean).join(" ")}</dd></>}
        {report.serialNumber && <><dt>{t("Serienummer", "Serial number")}</dt><dd>{report.serialNumber}</dd></>}
        <dt>{t("Engangsvalg af optisk opstart", "One-time optical boot")}</dt>
        <dd>{report.canSetBootOnce ? t("Tilgængeligt", "Available") : t("Utilgængeligt", "Unavailable")}</dd>
      </dl>
      {report.slots.length ? <ul className="bmc-slots" aria-label={t("Optiske mediepladser", "Optical media slots")}>
        {report.slots.map(slot => <li key={slot.path}>
          <strong className="digest">{slot.path}</strong>
          <dl className="properties">
            <dt>{t("Medie isat", "Media inserted")}</dt><dd>{slot.inserted == null ? unknown : slot.inserted ? yes : no}</dd>
            <dt>{t("Skrivebeskyttet", "Write protected")}</dt><dd>{slot.writeProtected == null ? unknown : slot.writeProtected ? yes : no}</dd>
            <dt>{t("Understøtter montering", "Supports mounting")}</dt><dd>{slot.canInsert ? yes : no}</dd>
          </dl>
        </li>)}
      </ul> : <p className="empty">{t("BMC’en rapporterede ingen optiske pladser.", "The BMC reported no optical slots.")}</p>}
    </div>}
    {canLaunch && <BMCLaunchPanel target={target} csrf={csrf} t={t}
      onQueued={() => { setReport(undefined); setTarget(undefined); }} />}
  </section>;
}
