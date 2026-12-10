import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import TerminalPage from './Terminal';
import { Terminal as FakeTerm } from '@/test/xterm-mock';

// #155: PTY output goes through a terminal emulator instead of a <pre>, so
// escape sequences are interpreted rather than printed, keys reach the shell
// unchanged, and the PTY learns the emulator's real size.

vi.mock('@xterm/xterm', () => import('@/test/xterm-mock'));
vi.mock('@xterm/addon-fit', () => import('@/test/xterm-mock'));
vi.mock('@/lib/api', () => ({
  requestPin: () => Promise.resolve('111111'),
  terminalWSURL: () => Promise.resolve('ws://127.0.0.1/api/v1/terminal?ticket=t'),
}));

class WSMock {
  static OPEN = 1;
  static instances: WSMock[] = [];
  readyState = 0;
  binaryType = 'blob';
  sent: string[] = [];
  close = vi.fn();
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: ((e: { code: number; reason: string }) => void) | null = null;
  constructor() {
    WSMock.instances.push(this);
  }
  send(data: string) {
    this.sent.push(data);
  }
  open() {
    this.readyState = WSMock.OPEN;
    this.onopen?.();
  }
}

const flush = () => act(async () => {});

async function connect() {
  render(<TerminalPage />);
  fireEvent.click(screen.getByRole('button', { name: /connect/i }));
  await flush();
  const ws = WSMock.instances[0];
  act(() => ws.open());
  const term = FakeTerm.instances[FakeTerm.instances.length - 1];
  return { ws, term };
}

describe('Terminal emulator (#155)', () => {
  beforeEach(() => {
    WSMock.instances = [];
    FakeTerm.instances = [];
    vi.stubGlobal('WebSocket', WSMock);
  });
  afterEach(() => vi.unstubAllGlobals());

  it('tells the PTY the emulator size, not a fixed 120x40', async () => {
    const { ws } = await connect();
    expect(ws.sent[0]).toBe(JSON.stringify({ type: 'resize', cols: 100, rows: 30 }));
  });

  it('hands escape sequences to the emulator untouched', async () => {
    const { ws, term } = await connect();
    const ls = '\x1b[?2004l\x1b[0m\x1b[01;34mapps.d\x1b[0m  uwas.yaml\r\n';
    act(() => ws.onmessage?.({ data: ls }));
    expect(term.written).toContain(ls);
  });

  it('decodes binary frames', async () => {
    const { ws, term } = await connect();
    act(() => ws.onmessage?.({ data: new TextEncoder().encode('héllo').buffer }));
    expect(term.written).toContain('héllo');
  });

  it('sends keystrokes, control keys included, straight to the shell', async () => {
    const { ws, term } = await connect();
    act(() => term.type('l'));
    act(() => term.type('\x03'));
    act(() => term.type('\x1b[A'));
    expect(ws.sent.slice(1)).toEqual(['l', '\x03', '\x1b[A']);
  });

  it('forwards emulator resizes to the PTY', async () => {
    const { ws, term } = await connect();
    act(() => term.resize(160, 48));
    expect(ws.sent).toContain(JSON.stringify({ type: 'resize', cols: 160, rows: 48 }));
  });

  it('does not send keystrokes before the socket is open', async () => {
    render(<TerminalPage />);
    fireEvent.click(screen.getByRole('button', { name: /connect/i }));
    await flush();
    const term = FakeTerm.instances[FakeTerm.instances.length - 1];
    act(() => term.type('x'));
    expect(WSMock.instances[0].sent).toEqual([]);
  });
});
