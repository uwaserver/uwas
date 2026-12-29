import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import TerminalPage from './Terminal';

const requestPin = vi.fn();
const terminalWSURL = vi.fn();
vi.mock('@xterm/xterm', () => import('@/test/xterm-mock'));
vi.mock('@xterm/addon-fit', () => import('@/test/xterm-mock'));
vi.mock('@/lib/api', () => ({
  requestPin: (...a: unknown[]) => requestPin(...a),
  terminalWSURL: (...a: unknown[]) => terminalWSURL(...a),
}));

const sockets: FakeSocket[] = [];
class FakeSocket {
  static OPEN = 1;
  readyState = 0;
  binaryType = '';
  onopen?: () => void;
  onmessage?: (e: { data: unknown }) => void;
  onerror?: () => void;
  onclose?: (e: { code: number; reason: string }) => void;
  send = vi.fn();
  constructor() { sockets.push(this); }
  open() { this.readyState = 1; this.onopen?.(); }
  // Closing a socket that is still connecting makes a browser fail the
  // connection: an error event, then close with 1006.
  close = vi.fn(() => {
    const connecting = this.readyState === 0;
    this.readyState = 3;
    queueMicrotask(() => { if (connecting) this.onerror?.(); this.onclose?.({ code: connecting ? 1006 : 1000, reason: '' }); });
  });
}
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

beforeEach(() => {
  sockets.length = 0;
  vi.stubGlobal('WebSocket', FakeSocket);
  requestPin.mockReset().mockResolvedValue('000000');
  terminalWSURL.mockReset().mockResolvedValue('ws://x/');
});
afterEach(() => { vi.unstubAllGlobals(); });

// F73760: a second click on Connect replaces the first attempt, whose failure
// was then reported over the session that works.
it('does not report the attempt a second Connect replaced', async () => {
  render(<TerminalPage />);
  const connect = async () => { fireEvent.click(screen.getByRole('button', { name: /connect/i })); await flush(); };
  await connect();
  await connect();
  expect(sockets).toHaveLength(2);
  await act(async () => { sockets[1].open(); });
  expect(screen.getByRole('button', { name: /disconnect/i })).toBeTruthy(); // control
  expect(screen.queryByText(/failed to connect/)).toBeNull();
});

it('control: reports a connection that fails', async () => {
  render(<TerminalPage />);
  fireEvent.click(screen.getByRole('button', { name: /connect/i }));
  await flush();
  await act(async () => { sockets[0].onerror?.(); });
  expect(screen.getByText(/failed to connect/)).toBeTruthy();
});

// F73760: leaving the page while the ticket was on its way still opened the
// shell, with nothing left to close it.
it('opens no shell for a page that is gone', async () => {
  let ticket!: (url: string) => void;
  terminalWSURL.mockImplementation(() => new Promise(r => { ticket = r; }));
  const { unmount } = render(<TerminalPage />);
  fireEvent.click(screen.getByRole('button', { name: /connect/i }));
  await flush();
  unmount();
  ticket('ws://x/');
  await flush();
  expect(sockets).toHaveLength(0);
});
