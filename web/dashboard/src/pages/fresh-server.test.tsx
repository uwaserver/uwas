import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import type { ReactElement } from 'react';
import AdminUsers from './AdminUsers';
import DBExplorer from './DBExplorer';
import Logs from './Logs';
import PHPConfig from './PHPConfig';

// What a new server answers: no PHP, no database, panel users off. The pages
// showed empty forms or a bare error instead of the next step.

const api = vi.hoisted(() => ({
  fetchAdminUsers: vi.fn(), fetchPHP: vi.fn(), fetchPHPConfig: vi.fn(), fetchPHPConfigRaw: vi.fn(),
  fetchDatabases: vi.fn(), fetchDBTables: vi.fn(), fetchDBColumns: vi.fn(), fetchLogs: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const show = async (page: ReactElement) => {
  render(<MemoryRouter>{page}</MemoryRouter>);
  await act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
};

describe('pages on a fresh server', () => {
  beforeEach(() => { vi.clearAllMocks(); });

  it('Admin Users says how to turn panel users on', async () => {
    api.fetchAdminUsers.mockRejectedValue(new Error('multi-user auth not enabled'));
    await show(<AdminUsers />);
    expect(screen.getByText('Panel users are turned off')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Settings' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Add User' })).toBeNull();
    expect(screen.queryByText('multi-user auth not enabled')).toBeNull();
  });

  it('PHP Configuration has no form without PHP', async () => {
    api.fetchPHP.mockResolvedValue([]);
    await show(<PHPConfig />);
    expect(screen.getByText('No PHP found')).toBeTruthy();
    expect(screen.queryByText('Memory Limit')).toBeNull();
  });

  it('DB Explorer says that there is no database', async () => {
    api.fetchDatabases.mockResolvedValue([]);
    await show(<DBExplorer />);
    expect(screen.getByText(/No databases yet/)).toBeTruthy();
  });

  it('Logs shows the newest request first, with a readable time', async () => {
    const entry = (path: string, time: string) => ({ time, host: 'a.test', method: 'GET', path, status: 200, bytes: 1, duration_ms: 1, remote: '1.2.3.4' });
    api.fetchLogs.mockResolvedValue([
      entry('/first', '2027-01-01T01:14:48.755464263+02:00'), entry('/second', '2027-01-01T01:14:49.1+02:00'),
    ]);
    await show(<Logs />);
    const text = document.body.textContent ?? '';
    expect(text.indexOf('/second')).toBeLessThan(text.indexOf('/first'));
    expect(text).toMatch(/20\d\d-\d\d-\d\d \d\d:14:48/);
    expect(text).not.toContain('755464263');
  });
});
