import { useEffect, useRef, useState } from "react";
import { api, RequestError } from "./api";
import { errorText, type Translate } from "./i18n";

type Selection = { manifestSha256: string; device: string; diskId?: string; offsiteStageId?: string };
type Mount = {
  state: "idle" | "preparing" | "mounted" | "stopping" | "expired" | "failed";
  mountpoint?: string; diskId?: string; device?: string; errorCode?: string;
};

export function useBackupMount(path: string, csrf: string, enabled: boolean) {
  const [mount, setMount] = useState<Mount>();
  const [working, setWorking] = useState(false);
  const [statusError, setStatusError] = useState<unknown>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const poll = useRef<AbortController>(null);
  const action = useRef<AbortController>(null);
  const url = path + "/mount";

  useEffect(() => {
    if (!enabled || working) return;
    const request = new AbortController();
    poll.current = request;
    let timer: number | undefined;
    async function read() {
      try {
        const status = await api<Mount>(url, "POST", { action: "status" }, csrf, { signal: request.signal });
        if (!request.signal.aborted) {
          setMount(status);
          setStatusError(null);
        }
      } catch (issue) {
        if (!request.signal.aborted) setStatusError(issue);
      } finally {
        if (!request.signal.aborted) timer = window.setTimeout(() => void read(), 3000);
      }
    }
    void read();
    return () => {
      request.abort();
      window.clearTimeout(timer);
    };
  }, [csrf, enabled, url, working]);

  useEffect(() => () => action.current?.abort(), [url]);

  async function change(kind: "start" | "stop", selection?: Selection) {
    if (action.current || !enabled) return;
    const request = new AbortController();
    action.current = request;
    poll.current?.abort();
    setWorking(true);
    setActionError(null);
    setStatusError(null);
    try {
      const status = await api<Mount>(url, "POST", { action: kind, ...selection }, csrf, { signal: request.signal });
      if (!request.signal.aborted) setMount(status);
    } catch (issue) {
      if (!request.signal.aborted) setActionError(issue);
    } finally {
      action.current = null;
      if (!request.signal.aborted) setWorking(false);
    }
  }

  const canStart = !working && statusError === null && mount !== undefined &&
    ["idle", "expired", "failed"].includes(mount.state);
  return { mount, working, error: actionError ?? statusError, canStart,
    start: (selection: Selection) => change("start", selection), stop: () => change("stop") };
}

export function BackupMountDetails({ control, dataDisks, t }: {
  control: ReturnType<typeof useBackupMount>; dataDisks?: { id: string; slot: number }[]; t: Translate;
}) {
  const { mount, error, working } = control;
  const canStop = mount?.state === "mounted" || mount?.state === "preparing";
  const failure = error ?? (mount?.errorCode ? new RequestError(409, mount.errorCode) : null);
  const dataDisk = dataDisks?.find(disk => disk.id === mount?.diskId);
  const diskName = mount?.diskId ? t("Datadisk", "Data disk") + (dataDisk ? " " + dataDisk.slot : "") : t("Systemdisk", "System disk");
  return <>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {mount?.state === "preparing" && <p role="status">{t("Klargør skrivebeskyttet montering…", "Preparing a read-only mount…")}</p>}
    {mount?.state === "stopping" && <p role="status">{t("Afmonterer backupdisken…", "Unmounting the backup disk…")}</p>}
    {mount?.state === "expired" && <p role="status">{t("Monteringen er udløbet.", "The mount has expired.")}</p>}
    {mount?.state === "mounted" && <div className="field-note">
      <p role="status">{t("Monteret skrivebeskyttet", "Mounted read-only")} · {diskName} · {mount.device}</p>
      <code className="digest mono">{mount.mountpoint}</code>
      <p>{t("Åbn stien som root på værten. Monteringen udløber efter 15 minutter.", "Open the path as root on the host. The mount expires after 15 minutes.")}</p>
    </div>}
    {canStop && <button className="secondary" type="button" disabled={working} onClick={() => void control.stop()}>
      {t("Afmontér backupdisk", "Unmount backup disk")}
    </button>}
  </>;
}
