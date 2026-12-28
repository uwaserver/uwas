import { expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import AutoBlockPanel from './AutoBlockPanel';
import { ConfirmContext } from './useConfirm';

// F73433: the empty Duration field said "permanent", but a block sent without a
// duration gets the server's normal one (15m by default) and then expires.

vi.mock('@/lib/api', () => ({
  fetchAutoBlock: async () => ({ enabled: true, dry_run: false, firewall_sync: false, active_blocks: 0, total_detected: 0, window: '1m0s', thresholds: {}, blocks: [] }),
  autoBlockAdd: vi.fn(), autoBlockRemove: vi.fn(),
}));

it('does not promise a permanent block for an empty duration', async () => {
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><AutoBlockPanel /></ConfirmContext.Provider>);
  await act(async () => {});
  expect(screen.getByPlaceholderText('203.0.113.10')).toBeTruthy(); // control: the form is there
  expect(screen.queryByPlaceholderText('permanent')).toBeNull();
  expect(screen.getByPlaceholderText('default').title).toMatch(/"permanent"/);
});
