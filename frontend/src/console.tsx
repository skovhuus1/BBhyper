import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";
import type { Resource } from "./api";
import type { Translate } from "./i18n";

type Connection = "connecting" | "ready" | "disconnected" | "denied" | "missing" | "busy" | "unavailable";

const connectionLabels: Record<Connection, [string, string]> = {
  connecting: ["Forbinder til værten…", "Connecting to the host…"],
  ready: ["Tilsluttet", "Connected"],
  disconnected: ["Forbindelsen blev afbrudt", "The connection closed"],
  denied: ["Konsoladgangen er udløbet", "Console access has expired"],
  missing: ["VM’en findes ikke på værten", "The VM was not found on the host"],
  busy: ["Konsollen bruges af en anden session", "Another session is using the console"],
  unavailable: ["Konsollen er utilgængelig. Kontrollér, at VM’en kører.", "The console is unavailable. Check that the VM is running."],
};

const closeStatus: Partial<Record<number, Connection>> = {
  1001: "disconnected",
  4403: "denied",
  4404: "missing",
  4409: "busy",
  4503: "unavailable",
};

export default function SerialConsole({ resource, t, onClose }: {
  resource: Resource;
  t: Translate;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const viewport = useRef<HTMLDivElement>(null);
  const [attempt, setAttempt] = useState(0);
  const [connection, setConnection] = useState<Connection>("connecting");

  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => { element?.close(); };
  }, []);

  useEffect(() => {
    const container = viewport.current;
    if (!container) return;
    const terminal = new Terminal({
      cursorBlink: true,
      disableStdin: true,
      fontFamily: "Consolas, 'Liberation Mono', monospace",
      fontSize: 14,
      scrollback: 1000,
      theme: { background: "#101823", foreground: "#e5ecf4", cursor: "#80c8ff" },
    });
    const fit = new FitAddon();
    terminal.loadAddon(fit);
    terminal.open(container);
    const observer = new ResizeObserver(() => fit.fit());
    observer.observe(container);

    const url = new URL("/api/v1/hosts/" + encodeURIComponent(resource.hostId) +
      "/vms/" + encodeURIComponent(resource.externalId) + "/serial-console", window.location.href);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    const socket = new WebSocket(url);
    socket.binaryType = "arraybuffer";
    let connected = false;
    socket.onmessage = ({ data }) => {
      if (data === "ready" && !connected) {
        connected = true;
        terminal.options.disableStdin = false;
        setConnection("ready");
        terminal.focus();
      } else if (connected && data instanceof ArrayBuffer) {
        terminal.write(new Uint8Array(data));
      }
    };
    socket.onclose = ({ code }) => {
      terminal.options.disableStdin = true;
      setConnection(closeStatus[code] ?? (connected ? "disconnected" : "unavailable"));
    };
    function send(data: Uint8Array<ArrayBuffer>) {
      if (!connected || socket.readyState !== WebSocket.OPEN) return;
      if (socket.bufferedAmount + data.length > 1024 * 1024) {
        socket.close(4008, "Console input buffer full");
        return;
      }
      for (let offset = 0; offset < data.length; offset += 16384) {
        socket.send(data.subarray(offset, offset + 16384));
      }
    }
    const encoder = new TextEncoder();
    const typing = terminal.onData(data => send(encoder.encode(data)));
    const binary = terminal.onBinary(data => send(Uint8Array.from(data, char => char.charCodeAt(0))));
    return () => {
      socket.onmessage = null;
      socket.onclose = null;
      socket.close();
      typing.dispose();
      binary.dispose();
      observer.disconnect();
      terminal.dispose();
    };
  }, [attempt, resource.externalId, resource.hostId]);

  return <dialog ref={dialog} className="serial-console surface" aria-labelledby="serial-console-title" onCancel={event => {
    event.preventDefault();
    onClose();
  }}>
    <header className="serial-console-heading">
      <div>
        <h2 id="serial-console-title">{t("Seriel konsol", "Serial console")} · {resource.name}</h2>
        <p role="status">{t(...connectionLabels[connection])}</p>
      </div>
      <div className="serial-console-actions">
        {connection !== "connecting" && connection !== "ready" &&
          <button type="button" className="secondary" onClick={() => {
            setConnection("connecting");
            setAttempt(attempt + 1);
          }}>{t("Forbind igen", "Reconnect")}</button>}
        <button type="button" className="secondary" onClick={onClose}>{t("Luk", "Close")}</button>
      </div>
    </header>
    <div className="serial-console-terminal" ref={viewport} aria-label={t("VM-terminal", "VM terminal")} />
  </dialog>;
}
