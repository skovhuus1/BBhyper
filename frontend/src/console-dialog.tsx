import { useEffect, useRef, type ReactNode } from "react";
import type { Resource } from "./api";
import type { Translate } from "./i18n";

export type ConsoleKind = "serial" | "graphical";
export type ConsoleConnection = "connecting" | "ready" | "disconnected" | "denied" | "missing" | "busy" | "unavailable";
export type ConsoleProps = { resource: Resource; t: Translate; onClose?: () => void; embedded?: boolean };

const connectionLabels: Record<ConsoleConnection, [string, string]> = {
  connecting: ["Forbinder til værten…", "Connecting to the host…"],
  ready: ["Tilsluttet", "Connected"],
  disconnected: ["Forbindelsen blev afbrudt", "The connection closed"],
  denied: ["Konsoladgangen er udløbet", "Console access has expired"],
  missing: ["VM’en findes ikke på værten", "The VM was not found on the host"],
  busy: ["Konsollen bruges af en anden session", "Another session is using the console"],
  unavailable: ["Konsollen er utilgængelig. Kontrollér, at VM’en kører.", "The console is unavailable. Check that the VM is running."],
};

const closeStatus: Partial<Record<number, ConsoleConnection>> = {
  1001: "disconnected",
  4403: "denied",
  4404: "missing",
  4409: "busy",
  4503: "unavailable",
};

export function consoleConnectionClosed(code: number, connected: boolean) {
  return closeStatus[code] ?? (connected ? "disconnected" : "unavailable");
}

export function vmConsolePath(resource: Resource, kind: ConsoleKind) {
  return "/api/v1/hosts/" + encodeURIComponent(resource.hostId) +
    "/vms/" + encodeURIComponent(resource.externalId) + "/" + kind + "-console";
}

export function openConsoleSocket(path: string) {
  const url = new URL(path, window.location.href);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return new WebSocket(url);
}

export function ConsoleDialog({ title, kind, connection, t, onClose, onReconnect, actions, children, embedded, expanded }: {
  title: string; kind: ConsoleKind | "host"; connection: ConsoleConnection; t: Translate;
  onClose?: () => void; onReconnect: () => void; actions?: ReactNode; children: ReactNode; embedded?: boolean; expanded?: boolean;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => { element?.close(); };
  }, []);

  const status = kind === "host" && connection === "unavailable" ? t("Værtskonsollen er utilgængelig. Kontrollér værtsforbindelsen.", "The host console is unavailable. Check the host connection.") :
    kind === "host" && connection === "missing" ? t("Værten findes ikke.", "The host was not found.") :
    t(...connectionLabels[connection]);
  const content = <>
    <header className="vm-console-heading">
      <div>
        <h2 id="vm-console-title">{title}</h2>
        <p role="status">{status}</p>
      </div>
      <div className="vm-console-actions">
        {actions}
        {connection !== "connecting" && connection !== "ready" &&
          <button type="button" className="secondary" onClick={onReconnect}>{t("Forbind igen", "Reconnect")}</button>}
        {onClose && <button type="button" className="secondary" onClick={onClose}>{t("Luk", "Close")}</button>}
      </div>
    </header>
    {children}
  </>;
  const className = "vm-console surface" + (embedded ? " vm-console-embedded" : "") + (expanded ? " vm-console-expanded" : "");
  if (embedded) return <section className={className} data-console={kind} aria-labelledby="vm-console-title">{content}</section>;
  return <dialog ref={dialog} className={className} data-console={kind} aria-labelledby="vm-console-title" onCancel={event => {
    event.preventDefault();
    onClose?.();
  }}>{content}</dialog>;
}
