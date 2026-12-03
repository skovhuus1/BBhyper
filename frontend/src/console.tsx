import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";
import type { Host, Resource } from "./api";
import { ConsoleDialog, consoleConnectionClosed, openConsoleSocket, vmConsolePath, type ConsoleConnection, type ConsoleProps } from "./console-dialog";

type TerminalProps = Omit<ConsoleProps, "resource"> & (
  { resource: Resource; host?: never } | { host: Pick<Host, "id" | "name">; resource?: never }
);

export default function SerialConsole({ resource, host, t, onClose, embedded }: TerminalProps) {
  const onHost = Boolean(host);
  const path = host ? "/api/v1/hosts/" + encodeURIComponent(host.id) + "/console" : vmConsolePath(resource, "serial");
  const title = host ? t("Værtskonsol som root", "Host root console") + " · " + host.name :
    t("Seriel konsol", "Serial console") + " · " + resource.name;
  const viewport = useRef<HTMLDivElement>(null);
  const [attempt, setAttempt] = useState(0);
  const [connection, setConnection] = useState<ConsoleConnection>("connecting");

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

    const socket = openConsoleSocket(path);
    socket.binaryType = "arraybuffer";
    let connected = false;
    socket.onmessage = ({ data }) => {
      if (data === "ready" && !connected) {
        connected = true;
        terminal.options.disableStdin = false;
        setConnection("ready");
        sendSize(terminal.cols, terminal.rows);
        terminal.focus();
      } else if (connected && data instanceof ArrayBuffer) {
        terminal.write(new Uint8Array(data));
      }
    };
    socket.onclose = ({ code }) => {
      terminal.options.disableStdin = true;
      setConnection(consoleConnectionClosed(code, connected));
    };
    function sendSize(columns: number, rows: number) {
      if (!onHost || !connected || socket.readyState !== WebSocket.OPEN) return;
      const frame = new DataView(new ArrayBuffer(5));
      frame.setUint8(0, 1);
      frame.setUint16(1, Math.min(1000, Math.max(1, columns)));
      frame.setUint16(3, Math.min(500, Math.max(1, rows)));
      socket.send(frame);
    }
    function send(data: Uint8Array<ArrayBuffer>) {
      if (!connected || socket.readyState !== WebSocket.OPEN) return;
      if (socket.bufferedAmount + data.length + Math.ceil(data.length / 16384) > 1024 * 1024) {
        socket.close(4008, "Console input buffer full");
        return;
      }
      for (let offset = 0; offset < data.length; offset += 16384) {
        const chunk = data.subarray(offset, offset + 16384);
        if (onHost) {
          const frame = new Uint8Array(chunk.length + 1);
          frame.set(chunk, 1);
          socket.send(frame);
        } else {
          socket.send(chunk);
        }
      }
    }
    const encoder = new TextEncoder();
    const typing = terminal.onData(data => send(encoder.encode(data)));
    const binary = terminal.onBinary(data => send(Uint8Array.from(data, char => char.charCodeAt(0))));
    const resize = terminal.onResize(({ cols, rows }) => sendSize(cols, rows));
    return () => {
      socket.onmessage = null;
      socket.onclose = null;
      socket.close();
      typing.dispose();
      binary.dispose();
      resize.dispose();
      observer.disconnect();
      terminal.dispose();
    };
  }, [attempt, onHost, path]);

  return <ConsoleDialog title={title} kind={onHost ? "host" : "serial"}
    connection={connection} t={t} onClose={onClose} embedded={embedded} onReconnect={() => {
      setConnection("connecting");
      setAttempt(attempt + 1);
    }}>
    <div className="serial-console-terminal" ref={viewport} aria-label={onHost ? t("Værtsterminal", "Host terminal") : t("VM-terminal", "VM terminal")} />
  </ConsoleDialog>;
}
