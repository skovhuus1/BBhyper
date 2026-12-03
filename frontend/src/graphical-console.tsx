import RFB from "@novnc/novnc";
import { useEffect, useRef, useState } from "react";
import { ConsoleDialog, consoleConnectionClosed, openConsoleSocket, type ConsoleConnection, type ConsoleProps } from "./console-dialog";

export default function GraphicalConsole({ resource, t, onClose }: ConsoleProps) {
  const viewport = useRef<HTMLDivElement>(null);
  const viewer = useRef<RFB>(null);
  const [attempt, setAttempt] = useState(0);
  const [connection, setConnection] = useState<ConsoleConnection>("connecting");
  const [zoom, setZoom] = useState(100);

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
    }} actions={<>
      <div className="console-zoom" role="group" aria-label={t("Zoom på VM-skærm", "VM display zoom")}>
        <button type="button" className="secondary" aria-label={t("Zoom ud", "Zoom out")} disabled={zoom === 100}
          onClick={() => setZoom(value => Math.max(100, value - 25))}>−</button>
        <output aria-live="polite">{zoom}%</output>
        <button type="button" className="secondary" aria-label={t("Zoom ind", "Zoom in")} disabled={zoom === 250}
          onClick={() => setZoom(value => Math.min(250, value + 25))}>+</button>
        <button type="button" className="secondary" disabled={zoom === 100} onClick={() => setZoom(100)}>
          {t("Tilpas", "Fit")}
        </button>
      </div>
      <button type="button" className="secondary" onClick={() => {
        viewer.current?.sendCtrlAltDel();
        viewer.current?.focus();
      }}>{t("Send Ctrl+Alt+Del", "Send Ctrl+Alt+Del")}</button>
    </>}>
    <div className="graphical-console-scroll" role="region" aria-label={t("VM-skærm", "VM display")}>
      <div className="graphical-console-screen" ref={viewport} style={{width: `${zoom}%`, height: `${zoom}%`}} />
    </div>
  </ConsoleDialog>;
}
