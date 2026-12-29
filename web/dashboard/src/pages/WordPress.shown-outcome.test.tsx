import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import WordPress from './WordPress';

const api = vi.hoisted(() => ({
  fetchDomains: vi.fn(), installWordPress: vi.fn(), fetchWPInstallStatus: vi.fn(), fetchDBStatus: vi.fn(), fetchDockerDBs: vi.fn(),
  fetchWPSites: vi.fn(), fetchWPSiteDetail: vi.fn(), wpUpdateCore: vi.fn(), wpUpdatePlugins: vi.fn(), wpPluginAction: vi.fn(),
  wpFixPermissions: vi.fn(), wpToggleDebug: vi.fn(), wpErrorLog: vi.fn(), wpListUsers: vi.fn(), wpChangePassword: vi.fn(),
  wpSecurityStatus: vi.fn(), wpHarden: vi.fn(), wpOptimizeDB: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
const flush = () => act(async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); });
const site = {
  domain: 'a.example', version: '6.8', db_name: 'wp', db_user: 'u', db_host: 'localhost', admin_url: 'https://a.example/wp-admin/',
  plugins: [], themes: [], health: { plugin_updates: 0, theme_updates: 0, core_update: false, ssl: false, debug: false, php_version: '' },
  permissions: { wp_config: '', wp_content: '', uploads: '', htaccess: '', owner: '', writable: true },
};
const mount = async () => { render(<MemoryRouter><WordPress /></MemoryRouter>); await flush(); };
const expand = async () => { fireEvent.click(screen.getByText('a.example')); await flush(); };
const click = async (name: RegExp) => { fireEvent.click(screen.getByRole('button', { name })); await flush(); };

beforeEach(() => {
  Object.values(api).forEach(fn => fn.mockReset());
  api.fetchWPSites.mockResolvedValue([site]);
  api.fetchWPSiteDetail.mockResolvedValue(site);
  api.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'php' }, { host: 'b.example', type: 'php' }]);
  api.fetchDBStatus.mockResolvedValue({ installed: true, running: true });
  api.fetchDockerDBs.mockResolvedValue({ containers: [] });
  api.fetchWPInstallStatus.mockResolvedValue({ status: 'idle' });
  api.wpSecurityStatus.mockResolvedValue({ table_prefix: 'wp_' });
  api.wpListUsers.mockResolvedValue([]);
});
afterEach(() => { vi.useRealTimers(); });

// F73757: leaving or reloading the page during an install lost sight of it, and
// with it the database password shown at its end.
it('follows an install that was running when the page opened', async () => {
  vi.useFakeTimers();
  api.fetchWPInstallStatus.mockResolvedValue({ status: 'running', domain: 'b.example' });
  await mount();
  expect(screen.getByText(/Installing WordPress on b\.example/)).toBeTruthy();
  api.fetchWPInstallStatus.mockResolvedValue({ status: 'done', domain: 'b.example', db_pass: 's3cret' });
  await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
  expect(screen.getByText('s3cret')).toBeTruthy();
});

it('control: opens on the sites when no install is running', async () => {
  await mount();
  expect(screen.getByText('a.example')).toBeTruthy();
  expect(screen.queryByText(/Installing WordPress on/)).toBeNull();
});

// F73758: a failed security check read "Loading security status..." for good,
// and users still being read as "No users found".
it('says that the security status could not be loaded', async () => {
  let fail!: (e: Error) => void;
  api.wpSecurityStatus.mockImplementation(() => new Promise((_, reject) => { fail = reject; }));
  await mount();
  await expand();
  await click(/^Security$/);
  expect(screen.getByText('Loading security status...')).toBeTruthy(); // control
  await act(async () => { fail(new Error('wp-config unreadable')); });
  expect(screen.queryByText('Loading security status...')).toBeNull();
  expect(screen.getByText(/wp-config unreadable/)).toBeTruthy();
});

it('does not say "No users found" while they are being read', async () => {
  let answer!: (u: unknown[]) => void;
  api.wpListUsers.mockImplementation(() => new Promise(r => { answer = r; }));
  await mount();
  await expand();
  await click(/^Users$/);
  expect(screen.queryByText(/No users found/)).toBeNull();
  await act(async () => { answer([]); });
  expect(screen.getByText(/No users found/)).toBeTruthy(); // control
});

// F73759: Fix Permissions and Update Core answer 200 and name the steps that
// failed in their output, which the page threw away.
it.each([['wpFixPermissions', /Fix Permissions/], ['wpUpdateCore', /Update Core/]] as const)('%s shows the steps that failed', async (fn, button) => {
  await mount();
  await expand();
  api[fn].mockResolvedValueOnce({ status: 'fixed', output: 'Files set to 644\nupgrade, uploads, .tmp directories created\n' });
  await click(button);
  expect(screen.queryByText(/warning/i)).toBeNull(); // control
  api[fn].mockResolvedValueOnce({ status: 'fixed', output: 'Files set to 644\nwarning: chown -R www-data:www-data failed: exit status 1\n' });
  await click(button);
  expect(screen.getByText(/warning: chown -R www-data:www-data failed/)).toBeTruthy();
  expect(screen.queryByText(/Files set to 644/)).toBeNull();
});

// F73763: the result of one tab stayed on under the other's heading: the
// cleanup report as "Debug Log", an error log as the cleanup's "Result".
it('does not show the database cleanup as the debug log', async () => {
  api.wpOptimizeDB.mockResolvedValue({ output: 'Revisions deleted: 3' });
  await mount();
  await expand();
  await click(/DB Optimize/);
  await click(/Optimize Database/);
  expect(screen.getByText('Revisions deleted: 3')).toBeTruthy(); // control
  await click(/^Overview$/);
  expect(screen.queryByText('Revisions deleted: 3')).toBeNull();
});
