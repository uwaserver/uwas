import { it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import WordPress from './WordPress';

const api = vi.hoisted(() => ({
  fetchDomains: vi.fn(), installWordPress: vi.fn(), fetchWPInstallStatus: vi.fn(), fetchDBStatus: vi.fn(),
  fetchDockerDBs: vi.fn(), fetchWPSites: vi.fn(), fetchWPSiteDetail: vi.fn(), wpUpdateCore: vi.fn(),
  wpUpdatePlugins: vi.fn(), wpPluginAction: vi.fn(), wpFixPermissions: vi.fn(), wpToggleDebug: vi.fn(),
  wpErrorLog: vi.fn(), wpListUsers: vi.fn(), wpChangePassword: vi.fn(), wpSecurityStatus: vi.fn(),
  wpHarden: vi.fn(), wpOptimizeDB: vi.fn(),
}));
vi.mock('@/lib/api', () => api);

const flush = () => act(async () => {});

beforeEach(() => {
  vi.useFakeTimers();
  api.fetchWPSites.mockResolvedValue([]);
  api.fetchDomains.mockResolvedValue([{ host: 'wp.example', type: 'php', aliases: null }]);
  api.fetchDBStatus.mockResolvedValue({ installed: true, running: true });
  api.fetchDockerDBs.mockResolvedValue({ containers: [] });
  api.installWordPress.mockResolvedValue({ status: 'started' });
});
afterEach(() => { vi.useRealTimers(); });

async function install(error?: string) {
  api.fetchWPInstallStatus.mockResolvedValue({ status: 'done', domain: 'wp.example', db_name: 'wp_x', admin_url: 'https://wp.example/', error });
  render(<MemoryRouter><WordPress /></MemoryRouter>);
  await flush();
  fireEvent.click(screen.getAllByRole('button', { name: /install wordpress/i })[0]);
  await flush();
  await act(async () => { await vi.advanceTimersByTimeAsync(2_100); });
  expect(screen.getByText(/WordPress installed!/)).toBeTruthy();
}

// F73298: the site could not reach its database, and the page only said
// "WordPress installed!".
it('says when the database was not created', async () => {
  await install('the database was not created: access denied');
  expect(screen.getByRole('alert').textContent).toMatch(/access denied/);
});

it('control: a complete install shows no warning', async () => {
  await install();
  expect(screen.queryByRole('alert')).toBeNull();
});
