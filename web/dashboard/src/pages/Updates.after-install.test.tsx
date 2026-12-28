import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Updates from './Updates';
import { ConfirmContext } from '@/components/useConfirm';

const api = vi.hoisted(() => ({ checkUpdate: vi.fn(), performUpdate: vi.fn() }));
vi.mock('@/lib/api', () => api);

const confirmValue = {
  confirmAction: vi.fn().mockResolvedValue(true),
  promptText: vi.fn().mockResolvedValue(null),
};
const flush = () => act(async () => {});
const INFO = { current_version: '1.0.0', latest_version: '1.1.0', update_available: true, published_at: '' };

// F73277: until the restart the old process still answers "update available",
// so the page offered the version it had just installed, and a second click
// downloaded it and restarted the server again.
describe('Updates after an install', () => {
  beforeEach(() => { api.checkUpdate.mockResolvedValue(INFO); });

  it('does not offer the version it has just installed', async () => {
    api.performUpdate.mockResolvedValue({ status: 'updated', from: '1.0.0', to: '1.1.0', message: 'Restarting UWAS...' });
    render(<ConfirmContext.Provider value={confirmValue}><Updates /></ConfirmContext.Provider>);
    fireEvent.click(screen.getByRole('button', { name: /check for updates/i }));
    await flush();
    fireEvent.click(screen.getByRole('button', { name: /install update/i })); // control: offered before
    await flush();
    expect(screen.getByText(/Updated from/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /install update/i })).toBeNull();
    // Re-check asks the server again and may offer it, if the restart failed.
    fireEvent.click(screen.getByRole('button', { name: /re-check/i }));
    await flush();
    expect(screen.getByRole('button', { name: /install update/i })).toBeInTheDocument();
  });

  it('says so when there was nothing to install any more', async () => {
    api.performUpdate.mockResolvedValue({ status: 'up-to-date', version: '1.1.0' });
    render(<ConfirmContext.Provider value={confirmValue}><Updates /></ConfirmContext.Provider>);
    fireEvent.click(screen.getByRole('button', { name: /check for updates/i }));
    await flush();
    fireEvent.click(screen.getByRole('button', { name: /install update/i }));
    await flush();
    expect(screen.queryByText(/Updated from/)).toBeNull();
  });
});
