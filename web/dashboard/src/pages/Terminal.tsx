import { useState, useRef, useEffect, useCallback } from 'react';
import { Terminal as TerminalIcon, X, AlertTriangle } from 'lucide-react';
import { Terminal as XTerm } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import { terminalWSURL, requestPin } from '@/lib/api';

// The shell runs with TERM=xterm-256color and the server relays raw PTY bytes,
// so the page needs a real terminal emulator: a <pre> showed colour codes,
// window titles and bracketed-paste toggles as text, and full-screen programs
// (nano, less, htop) could not work at all (#155).
// The server ends the session on a message over 64 KB (maxWSPayload in
// internal/terminal/handler.go), so a large paste goes out in parts (F73200).
// 16K UTF-16 units are at most 48 KB of UTF-8.
const maxInputUnits = 16 * 1024;

function sendInput(ws: WebSocket, data: string) {
  for (let start = 0; start < data.length;) {
    let end = Math.min(start + maxInputUnits, data.length);
    // Keep a surrogate pair together: each half alone is sent as U+FFFD.
    if (end < data.length && /[\uD800-\uDBFF]/.test(data[end - 1])) end--;
    ws.send(data.slice(start, end));
    start = end;
  }
}

export default function TerminalPage() {
  const [connected, setConnected] = useState(false);
  const [error, setError] = useState('');
  const wsRef = useRef<WebSocket | null>(null);
  const aliveRef = useRef(true);
  const hostRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<XTerm | null>(null);
  const fitRef = useRef<FitAddon | null>(null);

  const sendResize = useCallback((ws: WebSocket | null, cols: number, rows: number) => {
    if (ws && ws.readyState === WebSocket.OPEN && cols > 0 && rows > 0) {
      ws.send(JSON.stringify({ type: 'resize', cols, rows }));
    }
  }, []);

  const fit = useCallback(() => {
    try {
      fitRef.current?.fit();
    } catch {
      // The host has no size yet (hidden tab, first layout pass).
    }
  }, []);

  // One emulator for the life of the page; sessions reuse it.
  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    const term = new XTerm({
      cursorBlink: true,
      convertEol: false,
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace',
      fontSize: 13,
      scrollback: 5000,
      theme: { background: '#0d1117', foreground: '#c9d1d9', cursor: '#58a6ff' },
    });
    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(host);
    termRef.current = term;
    fitRef.current = fitAddon;
    term.writeln('Click "Connect" to start a terminal session.');

    const onData = term.onData(data => {
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN) sendInput(ws, data);
    });
    const onResize = term.onResize(({ cols, rows }) => sendResize(wsRef.current, cols, rows));

    const observer = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(() => fit()) : null;
    observer?.observe(host);
    fit();

    return () => {
      observer?.disconnect();
      onData.dispose();
      onResize.dispose();
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
    };
  }, [fit, sendResize]);

  const connect = useCallback(async () => {
    setError('');
    let pin: string | undefined;
    try {
      pin = await requestPin();
    } catch {
      setError('Pin required to access terminal.');
      return;
    }
    let url: string;
    try {
      url = await terminalWSURL(pin);
    } catch (e) {
      const msg = (e as Error).message || '';
      if (msg === 'invalid_pin') setError('Wrong PIN. Press Connect to try again.');
      else if (/too many failed attempts/i.test(msg)) setError('Too many wrong PINs from this address. Wait a few minutes, then try again.');
      else setError(`Failed to obtain terminal connection${msg ? `: ${msg}` : '.'}`);
      return;
    }
    // The page was left meanwhile: nothing would close this shell (F73760).
    if (!aliveRef.current) return;
    // A second Connect during the async window must not orphan the first
    // socket: close it before replacing. Its close event is delivered
    // asynchronously after this, so onclose below ignores superseded sockets.
    wsRef.current?.close();
    const ws = new WebSocket(url);
    ws.binaryType = 'arraybuffer';
    wsRef.current = ws;

    ws.onopen = () => {
      if (wsRef.current !== ws) return;
      setConnected(true);
      const term = termRef.current;
      term?.reset();
      fit();
      // Tell the PTY the real size of the emulator instead of a fixed 120x40.
      sendResize(ws, term?.cols ?? 120, term?.rows ?? 40);
      term?.focus();
    };

    ws.onmessage = (e) => {
      if (wsRef.current !== ws) return;
      const data = e.data;
      termRef.current?.write(typeof data === 'string' ? data : new Uint8Array(data as ArrayBuffer));
    };

    ws.onerror = () => {
      if (wsRef.current !== ws) return; // closed for a newer attempt (F73760)
      // Don't echo the URL — it carries the short-lived auth ticket as a
      // query parameter (WebSockets can't send headers) and would sit on
      // screen for anyone shoulder-surfing.
      setError('WebSocket failed to connect. Check the server logs.');
    };
    ws.onclose = (e) => {
      if (wsRef.current !== ws) return; // superseded socket — it no longer owns the session state
      setConnected(false);
      wsRef.current = null;
      termRef.current?.write('\r\n\x1b[90m[session closed]\x1b[0m\r\n');
      if (e.code === 1006) setError('Connection lost (abnormal close). The server may have rejected the WebSocket upgrade: check the admin PIN, then any proxy in front of the panel.');
      else if (e.code !== 1000 && e.code !== 1005) setError(`Connection closed: code ${e.code} ${e.reason || ''}`);
    };
  }, [fit, sendResize]);

  const disconnect = () => {
    wsRef.current?.close();
    setConnected(false);
  };

  // Cleanup on unmount
  useEffect(() => {
    aliveRef.current = true;
    return () => { aliveRef.current = false; wsRef.current?.close(); };
  }, []);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Terminal</h1>
          <p className="text-sm text-muted-foreground">Browser-based shell access (Linux only)</p>
        </div>
        {!connected ? (
          <button onClick={connect}
            className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover">
            <TerminalIcon size={16} /> Connect
          </button>
        ) : (
          <button onClick={disconnect}
            className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
            <X size={16} /> Disconnect
          </button>
        )}
      </div>

      {error && (
        <div className="flex items-center gap-2 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <AlertTriangle size={16} className="shrink-0" /> {error}
        </div>
      )}

      <div className="rounded-lg border border-border dark-surface bg-[#0d1117] p-2">
        <div ref={hostRef} data-testid="terminal-host" className="h-[60vh] w-full" />
      </div>

      <p className="text-xs text-muted-foreground">
        Keys go straight to the shell, so <kbd className="rounded bg-accent px-1">Ctrl+C</kbd> interrupts and
        full-screen programs (nano, less, htop) work. Copy and paste through the browser&apos;s right-click menu.
      </p>
    </div>
  );
}
