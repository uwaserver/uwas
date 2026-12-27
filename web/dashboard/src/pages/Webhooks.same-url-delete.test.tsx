import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Webhooks from './Webhooks';

// F73054: two webhooks may share a URL (one receiver, different events or
// secrets). Delete looked the target up by URL alone, so deleting the second
// one removed the first.

const apiMocks = vi.hoisted(() => ({
  fetchWebhooks: vi.fn(), createWebhook: vi.fn(), deleteWebhook: vi.fn(), testWebhook: vi.fn(), fetchFeatures: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});
const hook = (events: string[], over = {}) => ({
  url: 'https://a.example/hook', events, headers: {}, secret: '', retry: 3, timeout: 30, enabled: true, ...over,
});
const BACKUPS = hook(['backup.failed']);
const LOGINS = hook(['login.failed']);
const OTHER = hook([], { url: 'https://b.example/hook' });

async function deleteRow(row: number) {
  fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[row]);
  fireEvent.click(screen.getByRole('button', { name: 'Yes' }));
  await flush();
}

describe('Webhooks delete with a shared URL', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchFeatures.mockResolvedValue({});
    apiMocks.deleteWebhook.mockResolvedValue({ success: true });
  });

  it('control: deletes the clicked webhook when URLs differ', async () => {
    apiMocks.fetchWebhooks.mockResolvedValue([BACKUPS, OTHER]);
    render(<Webhooks />); await flush();
    await deleteRow(1);
    expect(apiMocks.deleteWebhook).toHaveBeenCalledWith(1);
  });

  it('deletes the clicked one of two with the same URL', async () => {
    apiMocks.fetchWebhooks.mockResolvedValue([BACKUPS, LOGINS]);
    render(<Webhooks />); await flush();
    await deleteRow(1);
    expect(apiMocks.deleteWebhook).toHaveBeenCalledWith(1);
  });

  it('follows it when the list moved', async () => {
    apiMocks.fetchWebhooks.mockResolvedValueOnce([BACKUPS, LOGINS]).mockResolvedValue([OTHER, BACKUPS, LOGINS]);
    render(<Webhooks />); await flush();
    await deleteRow(1);
    expect(apiMocks.deleteWebhook).toHaveBeenCalledWith(2);
  });

  it('leaves the other one alone when the clicked one is gone', async () => {
    apiMocks.fetchWebhooks.mockResolvedValueOnce([BACKUPS, LOGINS]).mockResolvedValue([BACKUPS]);
    render(<Webhooks />); await flush();
    await deleteRow(1);
    expect(apiMocks.deleteWebhook).not.toHaveBeenCalled();
  });
});
