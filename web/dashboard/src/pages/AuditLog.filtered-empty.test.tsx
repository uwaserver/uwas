import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import AuditLog from './AuditLog';

const apiMocks = vi.hoisted(() => ({ fetchAuditLog: vi.fn() }));
vi.mock('@/lib/api', () => apiMocks);

const mount = async () => { render(<AuditLog />); await act(async () => {}); };
beforeEach(() => { apiMocks.fetchAuditLog.mockReset(); });

// F73733: a search without a hit, and a log that could not be loaded, both
// said "No audit entries yet", as if nothing had ever been recorded.
it('does not call the log empty when a search matches nothing', async () => {
  apiMocks.fetchAuditLog.mockResolvedValue([{ time: '2026-01-01T00:00:00Z', action: 'domain.delete', detail: 'a.example', ip: '', success: true }]);
  await mount();
  fireEvent.change(screen.getByPlaceholderText(/Search action/), { target: { value: 'nothing-like-this' } });
  expect(screen.queryByText('No audit entries yet')).toBeNull();
  expect(screen.getByText('No audit entries match the filter')).toBeTruthy();
});

it('does not call the log empty when it could not be loaded', async () => {
  apiMocks.fetchAuditLog.mockRejectedValue(new Error('upstream 502'));
  await mount();
  expect(screen.getByText('upstream 502')).toBeTruthy();
  expect(screen.queryByText('No audit entries yet')).toBeNull();
});

it('control: an empty log still says so', async () => {
  apiMocks.fetchAuditLog.mockResolvedValue([]);
  await mount();
  expect(screen.getByText('No audit entries yet')).toBeTruthy();
});

it('does not call the log empty while it is loading', async () => {
  apiMocks.fetchAuditLog.mockReturnValue(new Promise(() => {}));
  await mount();
  expect(screen.getByText('Loading audit log...')).toBeTruthy();
  expect(screen.queryByText('No audit entries yet')).toBeNull();
});
