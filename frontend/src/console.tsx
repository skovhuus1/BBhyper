import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";
import { ConsoleDialog, consoleConnectionClosed, openConsoleSocket, type ConsoleConnection, type ConsoleProps } from "./console-dialog";

export default function SerialConsole({ resource, t, onClose, embedded }: ConsoleProps) {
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

    const socket = openConsoleSocket(resource, "serial");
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
      setConnection(consoleConnectionClosed(code, connected));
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

  return <ConsoleDialog title={t("Seriel konsol", "Serial console") + " · " + resource.name} kind="serial"
    connection={connection} t={t} onClose={onClose} embedded={embedded} onReconnect={() => {
      setConnection("connecting");
      setAttempt(attempt + 1);
    }}>
    <div className="serial-console-terminal" ref={viewport} aria-label={t("VM-terminal", "VM terminal")} />
  </ConsoleDialog>;
}
