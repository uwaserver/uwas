import { describe, it, expect, vi } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import AutoBlockPanel from './AutoBlockPanel';
import { ConfirmContext } from './useConfirm';

const fetchAutoBlock = vi.hoisted(() => vi.fn());
vi.mock('@/lib/api', () => ({ fetchAutoBlock, autoBlockAdd: vi.fn(), autoBlockRemove: vi.fn() }));

const show = async () => {
  render(
    <ConfirmContext.Provider value={{ confirmAction: vi.fn(), promptText: vi.fn() }}>
      <AutoBlockPanel />
    </ConfirmContext.Provider>,
  );
  await act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
};

// F73702: a failed request read "Auto-block is disabled. Enable it…" on a server
// that was blocking.
describe('AutoBlockPanel, first load fails', () => {
  it('control: says disabled when the server says so', async () => {
    fetchAutoBlock.mockResolvedValue({ enabled: false });
    await show();
    expect(screen.getByText(/auto-block is disabled/i)).toBeTruthy();
  });
  it('does not call auto-block disabled', async () => {
    fetchAutoBlock.mockRejectedValue(new Error('Failed to fetch'));
    await show();
    expect(screen.getByText('Failed to fetch')).toBeTruthy();
    expect(screen.queryByText(/auto-block is disabled/i)).toBeNull();
    expect(screen.getByText(/could not be loaded/)).toBeTruthy();
  });
});
