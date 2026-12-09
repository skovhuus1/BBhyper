import { useEffect, useState } from "react";
import type { Resource } from "./api";
import type { Translate } from "./i18n";

type PreviewFrames = {
  shown?: number;
  pending?: number;
  failed: boolean;
};

export function VMConsolePreview({ vm, t, open }: { vm: Resource; t: Translate; open: () => void }) {
  const [frames, setFrames] = useState<PreviewFrames>(() => ({ pending: Date.now(), failed: false }));
  const { shown, pending, failed } = frames;
  const path = "/api/v1/hosts/" + encodeURIComponent(vm.hostId) +
    "/vms/" + encodeURIComponent(vm.externalId) + "/console-preview";

  useEffect(() => {
    if (pending !== undefined) return;
    function refresh() {
      if (document.hidden) return;
      setFrames(current => current.pending !== undefined ? current : {
        ...current, pending: Math.max(Date.now(), (current.shown ?? 0) + 1),
      });
    }
    const timer = setTimeout(refresh, 6000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [pending]);

  function settle(stamp: number, loaded: boolean) {
    setFrames(current => current.pending === stamp ? {
      shown: loaded ? stamp : current.shown,
      failed: !loaded,
    } : current);
  }

  return <button type="button" className="vm-console-preview" aria-label={t("Åbn interaktiv konsol", "Open interactive console")} onClick={open}>
    {[shown, pending].map(stamp => stamp !== undefined && <img key={stamp} src={path + "?frame=" + stamp}
      hidden={stamp !== shown} alt={stamp === shown ? t("Aktuelt billede af gæstens skærm", "Current guest display") : ""}
      draggable={false} onLoad={() => settle(stamp, true)} onError={() => settle(stamp, false)} />)}
    {shown === undefined && <span role="status">{failed ? t("Forhåndsvisning utilgængelig", "Preview unavailable") :
      t("Henter billede fra gæsten…", "Loading the guest display…")}</span>}
    {shown !== undefined && failed && <span className="vm-preview-cached" role="status">
      {t("Seneste billede", "Last frame")}
    </span>}
  </button>;
}
