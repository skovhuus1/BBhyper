import { useState } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type SSHState = { running: boolean; onBoot: boolean; revision: string };

export function HostSSHAccess({ host, csrf, t }: { host: string; csrf?: string; t: Translate }) {
  const [open, setOpen] = useState(false);
  const [state, setState] = useState<SSHState>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const path = "/hosts/" + host + "/ssh-access";

  async function read() {
    setState(undefined);
    setError(null);
    setPending(true);
    try {
      setState(await api<SSHState>(path));
    } catch (failure) {
      setError(failure);
    } finally {
      setPending(false);
    }
  }

  async function change(enabled: boolean) {
    if (!csrf || !state || pending) return;
    setError(null);
    setPending(true);
    try {
      setState(await api<SSHState>(path, "PUT", { enabled, revision: state.revision }, csrf));
    } catch (failure) {
      setState(undefined);
      setError(failure);
      try {
        setState(await api<SSHState>(path));
      } catch {
        // The retry button can read the state when the host becomes reachable.
      }
    } finally {
      setPending(false);
    }
  }

  return <div>
    <button className="secondary" type="button" aria-expanded={open} disabled={pending}
      onClick={() => { setOpen(!open); if (!open) void read(); }}>SSH</button>
    {open && <div>
      {pending && <small role="status">{t("Kontrollerer SSH…", "Checking SSH…")}</small>}
      {error !== null && <small role="alert" className="error">{errorText(error, t)}</small>}
      {state && <>
        <small>{state.running ? t("SSH kører", "SSH is running") : t("SSH er stoppet", "SSH is stopped")}{" · "}
          {state.onBoot ? t("Starter ved opstart", "Starts on boot") : t("Deaktiveret ved opstart", "Disabled on boot")}</small>
        {(!state.running || !state.onBoot) && <button className="secondary" type="button" disabled={pending || !csrf}
          onClick={() => void change(true)}>{t("Aktivér SSH", "Enable SSH")}</button>}
        {(state.running || state.onBoot) && <button className="secondary" type="button" disabled={pending || !csrf}
          onClick={() => void change(false)}>{t("Deaktivér SSH", "Disable SSH")}</button>}
      </>}
      {!state && !pending && <button className="secondary" type="button" onClick={() => void read()}>{t("Læs status igen", "Read status again")}</button>}
    </div>}
  </div>;
}
