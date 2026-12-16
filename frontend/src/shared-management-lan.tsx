import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type SharedManagementLANPlan, type SharedManagementLANState } from "./api";
import { errorText, type Translate } from "./i18n";

type LANChange = { action: "apply"; vlan: number; revision: string } |
  { action: "confirm" | "rollback"; id: string };
type Observation = { change: LANChange; previousID?: string; deadline: number };

function observedChange(wait: Observation, state: SharedManagementLANState) {
  if (wait.change.action === "apply") {
    return state.id !== wait.previousID && state.plan?.revision === wait.change.revision && state.status !== "applying";
  }
  return state.id === wait.change.id && ["confirmed", "rolled_back", "needs_review"].includes(state.status) &&
    (wait.change.action !== "rollback" || state.status !== "confirmed");
}

export function SharedManagementLAN({ host, active, csrf, t, openPortGroups, onChanged }: {
  host: Host; active: boolean; csrf?: string; t: Translate; openPortGroups?: () => void; onChanged?: () => void;
}) {
  const [opened, setOpened] = useState(false);
  const [vlan, setVLAN] = useState("");
  const [state, setState] = useState<SharedManagementLANState>();
  const [preview, setPreview] = useState<SharedManagementLANPlan>();
  const [busy, setBusy] = useState(false);
  const [readError, setReadError] = useState<unknown>(null);
  const [changeError, setChangeError] = useState<unknown>(null);
  const [waiting, setWaiting] = useState<Observation>();
  const [refresh, setRefresh] = useState(0);
  const inFlight = useRef<AbortController | null>(null);
  const previewDetails = useRef<HTMLDListElement>(null);
  const path = `/hosts/${encodeURIComponent(host.id)}/network/shared-lan`;
  const groups = (host.capabilities.portGroups ?? []).filter(group => group.vlan >= 2 && !group.internetSharing);
  const selected = vlan ? groups.find(group => String(group.vlan) === vlan) : groups.find(group => group.name === "LAN");
  const checking = state?.status === "pending" || state?.status === "applying";

  useEffect(() => () => inFlight.current?.abort(), []);
  useEffect(() => { if (preview) previewDetails.current?.focus(); }, [preview]);

  useEffect(() => {
    if (!active || !opened || busy) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const next = await api<SharedManagementLANState>(path, "GET", undefined, undefined, { signal: request.signal });
        if (request.signal.aborted) return;
        setState(next);
        setReadError(null);
        if (waiting && observedChange(waiting, next)) {
          setWaiting(undefined);
          if (next.status === "confirmed" || next.status === "rolled_back") onChanged?.();
        } else if (waiting && Date.now() >= waiting.deadline) {
          setWaiting(undefined);
          setChangeError(new RequestError(409, "shared_lan_change_unknown"));
        } else if (!waiting && next.status !== "pending" && next.status !== "applying") {
          return;
        }
      } catch (error) {
        if (request.signal.aborted) return;
        setReadError(error);
        if (!checking && !waiting) return;
        if (waiting && Date.now() >= waiting.deadline) {
          setWaiting(undefined);
          return;
        }
      }
      timer = setTimeout(() => void read(), 3000);
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [path, active, opened, busy, refresh, checking, waiting, onChanged]);

  async function send(change?: LANChange) {
    if (!csrf || inFlight.current || (!change && !selected)) return;
    const request = new AbortController();
    inFlight.current = request;
    setBusy(true);
    setChangeError(null);
    try {
      const options = { signal: AbortSignal.any([request.signal, AbortSignal.timeout(change ? 18000 : 15000)]) };
      if (!change && selected) {
        const plan = await api<SharedManagementLANPlan>(path + "/preview", "POST", { vlan: selected.vlan }, csrf, options);
        setPreview(plan);
      } else if (change) {
        const result = await api<SharedManagementLANState>(path, "POST", change, csrf, options);
        setState(result);
        setReadError(null);
        setPreview(undefined);
        if (result.status === "confirmed" || result.status === "rolled_back") onChanged?.();
      }
    } catch (error) {
      if (request.signal.aborted) return;
      if (change && (!(error instanceof RequestError) || error.status >= 500)) {
        setPreview(undefined);
        setWaiting({ change, previousID: state?.id, deadline: Date.now() + 120000 });
      } else {
        setChangeError(error);
      }
    } finally {
      inFlight.current = null;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (preview) {
      if (preview.linkUp) void send({ action: "apply", vlan: preview.portGroup.vlan, revision: preview.revision });
    } else {
      void send();
    }
  }

  const pending = state?.status === "pending";
  const confirmed = state?.status === "confirmed";
  const needsReview = state?.status === "needs_review";
  const changesAllowed = !!csrf && !busy && !readError && !waiting;
  const canStart = state?.status === "idle" || state?.status === "rolled_back";
  const plan = preview ?? state?.plan;
  const portGroup = plan && groups.find(item => item.vlan === plan.portGroup.vlan && item.generation === plan.portGroup.generation);

  return <details className="surface" id="shared-management-lan" onToggle={event => setOpened(event.currentTarget.open)}>
    <summary className="section-heading">{t("Del værtens LAN med VM’er", "Share the host LAN with VMs")}</summary>
    {opened && <div className="detail guest-uplink-form">
      {canStart && !preview && <p className="field-note">
        {t("Brug værtens managementport til routerens DHCP. Trafikken sendes utagget til routeren. VLAN-nummeret bruges kun internt. Den valgte portgruppe bliver standard for nye VM’er efter bekræftelse.",
          "Use the host management port for router DHCP. Traffic leaves untagged. The VLAN number is internal only. The selected port group becomes the default for new VMs after confirmation.")}
      </p>}
      {!state && !readError && <p role="status">{t("Henter LAN-status…", "Loading LAN status…")}</p>}
      {waiting && <p role="status">{t("Kontrollerer værtens netværksstatus…", "Checking the host network status…")}</p>}
      {!waiting && readError != null && <>
        <p className="error" role="alert">{errorText(readError, t)}</p>
        <div className="form-actions"><button type="button" className="secondary" onClick={() => setRefresh(previous => previous + 1)}>
          {t("Hent LAN-status igen", "Refresh LAN status")}
        </button></div>
      </>}
      {changeError != null && <p className="error" role="alert">{errorText(changeError, t)}</p>}
      {plan && <dl className="properties guest-uplink-properties" ref={previewDetails} tabIndex={preview ? -1 : undefined}
        aria-label={preview ? t("Forhåndsvisning af fælles LAN", "Shared LAN preview") : undefined}>
        <dt>{t("Fysisk port", "Physical port")}</dt><dd>{plan.device.interface} · {plan.device.mac}</dd>
        <dt>{t("Kabelforbindelse", "Physical link")}</dt><dd>{plan.linkUp ? t("Oppe", "Up") : t("Nede", "Down")}</dd>
        <dt>{t("LAN-portgruppe", "LAN port group")}</dt>
        <dd>{portGroup ? `${portGroup.name} (VLAN ${portGroup.vlan})` : `VLAN ${plan.portGroup.vlan}`}</dd>
        <dt>{t("Management", "Management")}</dt><dd>{plan.addresses.join(", ")} · {plan.method === "dhcp" ? "DHCP" : t("Statisk", "Static")}</dd>
        <dt>{t("Gateway", "Gateway")}</dt><dd>{plan.gateway}</dd>
      </dl>}
      {state?.status === "applying" && <p role="status">{t("Værten skifter netværk…", "The host is switching networks…")}</p>}
      {pending && state.id && <>
        <p role="status">{t(`Afventer bekræftelse · ${state.secondsRemaining ?? 0} sekunder`,
          `Awaiting confirmation · ${state.secondsRemaining ?? 0} seconds`)}</p>
        <p className="field-note">{t("Bekræft fra panelet over LAN. Værten gendanner den tidligere forbindelse, hvis tiden udløber.",
          "Confirm through the panel over LAN. The host restores its previous connection if the timer expires.")}</p>
        <div className="form-actions">
          <button type="button" className="secondary" disabled={!changesAllowed}
            onClick={() => void send({ action: "rollback", id: state.id! })}>{t("Tilbagefør", "Roll back")}</button>
          <button type="button" className="primary" disabled={!changesAllowed || !state.secondsRemaining}
            onClick={() => void send({ action: "confirm", id: state.id! })}>{t("Gem fælles LAN", "Save shared LAN")}</button>
        </div>
      </>}
      {confirmed && state.id && <>
        <p role="status">{t("Fælles LAN er aktivt og bruges som standard for nye VM’er.", "Shared LAN is active and is the default for new VMs.")}</p>
        <div className="form-actions"><button type="button" className="secondary" disabled={!changesAllowed}
          onClick={() => void send({ action: "rollback", id: state.id! })}>
          {t("Gendan den tidligere værtsforbindelse", "Restore the previous host connection")}
        </button></div>
      </>}
      {state?.status === "rolled_back" && !preview &&
        <p role="status">{t("Værtens tidligere forbindelse er gendannet.", "The previous host connection was restored.")}</p>}
      {needsReview && <p role="alert" className="error">{t("Værtens konfiguration er ændret uden for BBHyper. Kontrollér managementnettet fra værtskonsollen.",
        "The host configuration changed outside BBHyper. Check management networking from the host console.")}</p>}
      {canStart && groups.length === 0 && <div className="form-actions">
        <p className="field-note">{t("Fælles LAN kræver en lokal portgruppe med VLAN 2 eller højere.", "Shared LAN needs a local port group with VLAN 2 or higher.")}</p>
        {openPortGroups && <button className="secondary" type="button" onClick={openPortGroups}>
          {t("Opret portgruppe", "Create port group")}
        </button>}
      </div>}
      {canStart && groups.length > 0 && <form className="guest-uplink-form" onSubmit={submit}>
        {!preview && <label>{t("LAN-portgruppe", "LAN port group")}
          <select value={selected?.vlan ?? ""} onChange={event => { setVLAN(event.target.value); setChangeError(null); }}
            disabled={!changesAllowed} required>
            <option value="">{t("Vælg en lokal portgruppe", "Select a local port group")}</option>
            {groups.map(group => <option key={group.vlan} value={group.vlan}>{group.name} (VLAN {group.vlan})</option>)}
          </select>
        </label>}
        {preview && <p className="field-note">{t("Panelet kan miste forbindelsen kortvarigt. Nye VM’er bruger portgruppen, når du har gemt ændringen.",
          "The panel may briefly lose its connection. New VMs use the port group after you save the change.")}</p>}
        <div className="form-actions">
          {preview && <button className="secondary" type="button" disabled={busy} onClick={() => setPreview(undefined)}>{t("Tilbage", "Back")}</button>}
          <button className="primary" type="submit" disabled={!changesAllowed || (preview ? !preview.linkUp : !selected)}>
            {busy ? t("Arbejder…", "Working…") : preview ? t("Prøv fælles LAN", "Try shared LAN") : t("Forhåndsvis", "Preview")}
          </button>
        </div>
      </form>}
    </div>}
  </details>;
}
