import { useEffect, useState, type FormEvent } from "react";
import { api, RequestError, type Host } from "./api";
import { errorText, type Translate } from "./i18n";

type Route = { device: string; gateway: string };
type GatewayState = {
  id?: string;
  status: "idle" | "preview" | "pending" | "confirmed" | "rolled_back" | "needs_review";
  before?: Route;
  after?: Route;
  interface?: { address: string };
  revision?: string;
  origin?: "local" | "controller";
  reason?: string;
  secondsRemaining?: number;
  localOnly?: boolean;
};
type Command = { action: "preview" | "apply" | "confirm" | "rollback"; id: string; gateway?: string; revision?: string };

export function ManagementGateway({ host, csrf, t }: { host: Host; csrf?: string; t: Translate }) {
  const [opened, setOpened] = useState(false);
  const [gateway, setGateway] = useState("");
  const [state, setState] = useState<GatewayState>();
  const [preview, setPreview] = useState<GatewayState>();
  const [busy, setBusy] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [commandFailure, setCommandFailure] = useState<unknown>(null);
  const [retry, setRetry] = useState(0);
  const path = "/hosts/" + encodeURIComponent(host.id) + "/network/management-gateway";

  useEffect(() => {
    if (!opened || busy) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const next = await api<GatewayState>(path, "GET", undefined, undefined, { signal: request.signal });
        if (request.signal.aborted) return;
        setState(next);
        setFailure(null);
        if (reconnecting) setCommandFailure(null);
        setReconnecting(false);
        if (next.status !== "pending") return;
      } catch (error) {
        if (request.signal.aborted) return;
        setFailure(error);
        if (!reconnecting && state?.status !== "pending") return;
      }
      timer = setTimeout(() => void read(), 3000);
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [path, opened, busy, reconnecting, retry, state?.status]);

  async function send(command: Command) {
    if (!csrf || busy) return;
    setBusy(true);
    setCommandFailure(null);
    try {
      const result = await api<GatewayState>(path, "POST", command, csrf);
      if (command.action === "preview") setPreview(result);
      else {
        setPreview(undefined);
        setState(result);
      }
    } catch (error) {
      setCommandFailure(error);
      if (command.action !== "preview") {
        setPreview(undefined);
        if (!(error instanceof RequestError) || error.status >= 500) setReconnecting(true);
      }
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (preview?.id && preview.after && preview.revision) {
      void send({ action: "apply", id: preview.id, gateway: preview.after.gateway, revision: preview.revision });
    } else {
      void send({ action: "preview", id: crypto.randomUUID(), gateway: gateway.trim() });
    }
  }

  const pending = state?.status === "pending";
  const localOnly = state?.localOnly || (pending && state?.origin === "local");
  const supported = state?.before && state?.reason !== "unsupported";
  const canEdit = Boolean(csrf && supported && !localOnly && !reconnecting && !busy && !failure);
  const statusMessages = {
    confirmed: t("Den nye gateway er gemt.", "The new gateway was saved."),
    rolled_back: t("Den tidligere gateway er gendannet.", "The previous gateway was restored."),
    needs_review: t("Ruten er ændret uden for BBHyper. Kontrollér den fra den lokale konsol.",
      "The route changed outside BBHyper. Check it from the local console."),
  };
  const shownRoute = state?.status === "confirmed" || pending ? state.after : state?.before;

  return <details className="surface" onToggle={event => setOpened(event.currentTarget.open)}>
    <summary className="section-heading">{t("Management-gateway", "Management gateway")}</summary>
    {opened && <div className="detail">
      {!state && !failure && <p role="status">{t("Henter værtens gateway…", "Loading host gateway…")}</p>}
      {shownRoute && <dl className="properties">
        <dt>{t("Interface", "Interface")}</dt><dd>{shownRoute.device} · {state?.interface?.address}</dd>
        <dt>{t("Aktuel gateway", "Current gateway")}</dt><dd>{shownRoute.gateway}</dd>
        {preview?.after && <><dt>{t("Ny gateway", "New gateway")}</dt><dd>{preview.after.gateway}</dd></>}
      </dl>}
      {state?.reason === "unsupported" && <p className="field-note">
        {t("Værten skal have én statisk IPv4-rute via ifupdown.", "The host needs a single static IPv4 route through ifupdown.")}
      </p>}
      {localOnly && <p className="field-note">{t("Brug den lokale værtskonsol til denne ændring.", "Use the local host console for this change.")}</p>}
      {state && state.status in statusMessages && <p role="status">{statusMessages[state.status as keyof typeof statusMessages]}</p>}
      {reconnecting && <p role="status">{t("Forbindelsen blev afbrudt. Panelet prøver at hente status igen.",
        "The connection was interrupted. The panel is retrying the status check.")}</p>}
      {failure != null && !reconnecting && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {commandFailure != null && !reconnecting && !failure && <p className="error" role="alert">{errorText(commandFailure, t)}</p>}
      {failure != null && !pending && !reconnecting && <button className="secondary" type="button" onClick={() => setRetry(value => value + 1)}>
        {t("Hent status igen", "Refresh status")}
      </button>}
      {pending && state?.id && <>
        <p role="status">{t(`Afventer bekræftelse · ${state.secondsRemaining ?? 0} sekunder`,
          `Awaiting confirmation · ${state.secondsRemaining ?? 0} seconds`)}</p>
        <p className="field-note">{t("Værten gendanner den tidligere gateway, hvis ændringen ikke bekræftes.",
          "The host restores the previous gateway unless the change is confirmed.")}</p>
        {!localOnly && <div className="vm-form-actions">
          <button type="button" className="secondary" disabled={!canEdit}
            onClick={() => void send({ action: "rollback", id: state.id! })}>{t("Tilbagefør", "Roll back")}</button>
          <button type="button" className="primary" disabled={!canEdit || !state.secondsRemaining}
            onClick={() => void send({ action: "confirm", id: state.id! })}>{t("Gem gateway", "Save gateway")}</button>
        </div>}
      </>}
      {!pending && state?.status !== "needs_review" && supported && !localOnly && <form onSubmit={submit}>
        {!preview && <fieldset className="fields" disabled={!canEdit}><label>
          {t("Ny IPv4-gateway", "New IPv4 gateway")}
          <input required inputMode="decimal" maxLength={15} autoComplete="off" value={gateway}
            onChange={event => { setGateway(event.currentTarget.value); setCommandFailure(null); }} />
        </label></fieldset>}
        <div className="vm-form-actions">
          {preview && <button className="secondary" type="button" disabled={busy} onClick={() => setPreview(undefined)}>
            {t("Tilbage", "Back")}
          </button>}
          <button type="submit" className="primary" disabled={!canEdit}>
            {preview ? t("Prøv gateway i 90 sekunder", "Try gateway for 90 seconds") : t("Forhåndsvis", "Preview")}
          </button>
        </div>
      </form>}
    </div>}
  </details>;
}
