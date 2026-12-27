import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import TerminalPage from './Terminal';
import { Terminal as FakeTerm } from '@/test/xterm-mock';

vi.mock('@xterm/xterm', () => import('@/test/xterm-mock'));
vi.mock('@xterm/addon-fit', () => import('@/test/xterm-mock'));
vi.mock('@/lib/api', () => ({
  requestPin: () => Promise.resolve('111111'),
  terminalWSURL: () => Promise.resolve('ws://127.0.0.1/api/v1/terminal?ticket=t'),
}));

// maxWSPayload in internal/terminal/handler.go: a bigger message ends the session.
const SERVER_LIMIT = 64 * 1024;

class WSMock {
  static OPEN = 1;
  static last: WSMock;
  readyState = 0;
  sent: string[] = [];
  close = vi.fn();
  onopen: (() => void) | null = null;
  constructor() { WSMock.last = this; }
  send(data: string) { this.sent.push(data); }
}

// F73200: a paste was sent as one message; above 64 KB the server dropped the
// connection and the session with it.
describe('Terminal large paste', () => {
  beforeEach(() => { FakeTerm.instances = []; vi.stubGlobal('WebSocket', WSMock); });
  afterEach(() => vi.unstubAllGlobals());

  it('sends a paste in messages the server accepts, unchanged', async () => {
    render(<TerminalPage />);
    fireEvent.click(screen.getByRole('button', { name: /connect/i }));
    await act(async () => {});
    const ws = WSMock.last;
    act(() => { ws.readyState = 1; ws.onopen?.(); });
    const term = FakeTerm.instances.at(-1)!;
    ws.sent = [];
    act(() => term.type('ls -la\r'));
    expect(ws.sent).toEqual(['ls -la\r']); // control: keys go out as typed
    console.log('CONTROL OK');

    for (const text of ['x'.repeat(200_000), 'ş'.repeat(70_000), 'a' + '😀'.repeat(50_000)]) {
      ws.sent = [];
      act(() => term.type(text));
      const enc = new TextEncoder();
      const biggest = Math.max(...ws.sent.map(s => enc.encode(s).length));
      console.log(`EXPECTED: messages of at most ${SERVER_LIMIT} bytes ACTUAL: ${biggest}`);
      expect(biggest).toBeLessThanOrEqual(SERVER_LIMIT);
      // Encoded one by one, as WebSocket.send does: no character may be split.
      const dec = new TextDecoder();
      expect(ws.sent.map(s => dec.decode(enc.encode(s))).join('') === text).toBe(true);
    }
  });
});
