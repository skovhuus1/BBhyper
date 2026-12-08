import { useEffect, useState } from "react";
import type { Resource } from "./api";
import type { Translate } from "./i18n";

export function VMConsolePreview({ vm, t, open }: { vm: Resource; t: Translate; open: () => void }) {
  const [stamp, setStamp] = useState(Date.now);
  const [state, setState] = useState<"loading" | "ready" | "unavailable">("loading");
  const path = "/api/v1/hosts/" + encodeURIComponent(vm.hostId) +
    "/vms/" + encodeURIComponent(vm.externalId) + "/console-preview";

  useEffect(() => {
    function refresh() {
      if (!document.hidden) setStamp(Date.now());
    }
    const timer = setInterval(refresh, 6000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, []);

  return <button type="button" className="vm-console-preview" aria-label={t("Åbn interaktiv konsol", "Open interactive console")} onClick={open}>
    <img src={path + "?frame=" + stamp} hidden={state !== "ready"} alt={t("Aktuelt billede af gæstens skærm", "Current guest display")}
      onLoad={() => setState("ready")} onError={() => setState("unavailable")} />
    {state !== "ready" && <span role="status">{state === "unavailable" ? t("Forhåndsvisning utilgængelig", "Preview unavailable") :
      t("Henter billede fra gæsten…", "Loading the guest display…")}</span>}
  </button>;
}
