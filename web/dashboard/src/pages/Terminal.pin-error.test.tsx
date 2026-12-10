import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import TerminalPage from './Terminal';

// #154: a wrong PIN (or a lockout) is reported as such, not as a generic
// "Failed to obtain terminal connection" / WebSocket abnormal close.

const mockRequestPin = vi.fn();
const mockTerminalWSURL = vi.fn();

vi.mock('@xterm/xterm', () => import('@/test/xterm-mock'));
vi.mock('@xterm/addon-fit', () => import('@/test/xterm-mock'));

vi.mock('@/lib/api', () => ({
  requestPin: (...args: unknown[]) => mockRequestPin(...args),
  terminalWSURL: (...args: unknown[]) => mockTerminalWSURL(...args),
}));

const flush = () => act(async () => {});

describe('Terminal PIN errors', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockRequestPin.mockResolvedValue('000000');
  });

  it('says the PIN is wrong', async () => {
    mockTerminalWSURL.mockRejectedValue(new Error('invalid_pin'));
    render(<TerminalPage />);
    fireEvent.click(screen.getByRole('button', { name: /connect/i }));
    await flush();
    expect(screen.getByText(/Wrong PIN/)).toBeTruthy();
  });

  it('says the address is locked out', async () => {
    mockTerminalWSURL.mockRejectedValue(new Error('too many failed attempts; try again later'));
    render(<TerminalPage />);
    fireEvent.click(screen.getByRole('button', { name: /connect/i }));
    await flush();
    expect(screen.getByText(/Too many wrong PINs/)).toBeTruthy();
  });
});
