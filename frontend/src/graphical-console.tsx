import RFB from "@novnc/novnc";
import { useEffect, useRef, useState } from "react";
import { ConsoleDialog, consoleConnectionClosed, openConsoleSocket, type ConsoleConnection, type ConsoleProps } from "./console-dialog";

export default function GraphicalConsole({ resource, t, onClose }: ConsoleProps) {
  const viewport = useRef<HTMLDivElement>(null);
  const viewer = useRef<RFB>(null);
  const [attempt, setAttempt] = useState(0);
  const [connection, setConnection] = useState<ConsoleConnection>("connecting");

  useEffect(() => {
    const container = viewport.current;
    if (!container) return;
    const socket = openConsoleSocket(resource, "graphical");
    const rfb = new RFB(container, socket);
    viewer.current = rfb;
    rfb.scaleViewport = true;
    rfb.background = "#101823";
    let connected = false;
    function onConnect() {
      connected = true;
      setConnection("ready");
      rfb.focus();
    }
    function onSocketClose(event: CloseEvent) {
      setConnection(consoleConnectionClosed(event.code, connected));
    }
    rfb.addEventListener("connect", onConnect);
    socket.addEventListener("close", onSocketClose);
    return () => {
      rfb.removeEventListener("connect", onConnect);
      socket.removeEventListener("close", onSocketClose);
      viewer.current = null;
      if (socket.readyState < WebSocket.CLOSING) rfb.disconnect();
    };
  }, [attempt, resource.externalId, resource.hostId]);

  return <ConsoleDialog title={t("Grafisk konsol", "Graphical console") + " · " + resource.name} kind="graphical"
    connection={connection} t={t} onClose={onClose} onReconnect={() => {
      setConnection("connecting");
      setAttempt(attempt + 1);
    }} actions={<button type="button" className="secondary" onClick={() => {
      viewer.current?.sendCtrlAltDel();
      viewer.current?.focus();
    }}>{t("Send Ctrl+Alt+Del", "Send Ctrl+Alt+Del")}</button>}>
    <div className="graphical-console-screen" ref={viewport} role="region" aria-label={t("VM-skærm", "VM display")} />
  </ConsoleDialog>;
}
