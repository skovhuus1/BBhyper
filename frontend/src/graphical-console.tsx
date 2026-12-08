import RFB from "@novnc/novnc";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ConsoleDialog, consoleConnectionClosed, openConsoleSocket, vmConsolePath, type ConsoleConnection, type ConsoleProps } from "./console-dialog";

export default function GraphicalConsole({ resource, t, onClose, embedded }: ConsoleProps) {
  const region = useRef<HTMLDivElement>(null);
  const viewport = useRef<HTMLDivElement>(null);
  const viewer = useRef<RFB>(null);
  const [attempt, setAttempt] = useState(0);
  const [connection, setConnection] = useState<ConsoleConnection>("connecting");
  const [zoom, setZoom] = useState(100);
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    const container = viewport.current;
    if (!container) return;
    const socket = openConsoleSocket(vmConsolePath(resource, "graphical"));
    let rfb: RFB;
    try {
      rfb = new RFB(container, socket);
    } catch {
      socket.close();
      setConnection("unavailable");
      return;
    }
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

  useLayoutEffect(() => {
    const frame = region.current;
    if (!frame) return;
    const center = () => frame.scrollTo({
      left: Math.max(0, (frame.scrollWidth - frame.clientWidth) / 2),
      top: Math.max(0, (frame.scrollHeight - frame.clientHeight) / 2),
    });
    center();
    const resize = new ResizeObserver(center);
    resize.observe(frame);
    return () => resize.disconnect();
  }, [zoom, expanded]);

  return <ConsoleDialog title={t("Grafisk konsol", "Graphical console") + " · " + resource.name} kind="graphical"
    connection={connection} t={t} onClose={onClose} embedded={embedded} expanded={expanded} onReconnect={() => {
      setConnection("connecting");
      setAttempt(attempt + 1);
    }} actions={<>
      <div className="console-zoom" role="group" aria-label={t("Zoom på VM-skærm", "VM display zoom")}>
        <button type="button" className="secondary" aria-label={t("Zoom ud", "Zoom out")} disabled={connection !== "ready" || zoom === 100}
          onClick={() => setZoom(value => Math.max(100, value - 25))}>−</button>
        <output aria-live="polite">{zoom}%</output>
        <button type="button" className="secondary" aria-label={t("Zoom ind", "Zoom in")} disabled={connection !== "ready" || zoom === 250}
          onClick={() => setZoom(value => Math.min(250, value + 25))}>+</button>
        <button type="button" className="secondary" disabled={zoom === 100} onClick={() => setZoom(100)}>
          {t("Tilpas", "Fit")}
        </button>
      </div>
      <button type="button" className="secondary" onClick={() => setExpanded(value => !value)}>
        {expanded ? t("Gendan visning", "Restore view") : t("Udvid konsol", "Expand console")}
      </button>
      <button type="button" className="secondary" disabled={connection !== "ready"} onClick={() => {
        viewer.current?.sendCtrlAltDel();
        viewer.current?.focus();
      }}>{t("Send Ctrl+Alt+Del", "Send Ctrl+Alt+Del")}</button>
    </>}>
    <div ref={region} className="graphical-console-scroll" role="region" aria-label={t("VM-skærm", "VM display")}>
      <div className="graphical-console-screen" ref={viewport} style={{width: `${zoom}%`, height: `${zoom}%`}} />
    </div>
  </ConsoleDialog>;
}
