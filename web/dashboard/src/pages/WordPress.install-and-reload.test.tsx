import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import WordPress from './WordPress';

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(),
  installWordPress: vi.fn(),
  fetchWPInstallStatus: vi.fn(),
  fetchDBStatus: vi.fn(),
  fetchDockerDBs: vi.fn(),
  fetchWPSites: vi.fn(),
  fetchWPSiteDetail: vi.fn(),
  wpUpdateCore: vi.fn(),
  wpUpdatePlugins: vi.fn(),
  wpPluginAction: vi.fn(),
  wpFixPermissions: vi.fn(),
  wpToggleDebug: vi.fn(),
  wpErrorLog: vi.fn(),
  wpListUsers: vi.fn(),
  wpChangePassword: vi.fn(),
  wpSecurityStatus: vi.fn(),
  wpHarden: vi.fn(),
  wpOptimizeDB: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});
const mount = async () => {
  render(<MemoryRouter><WordPress /></MemoryRouter>);
  await flush();
};
const site = (plugins: unknown[], updates = 0) => ({
  domain: 'wp.example', web_root: '/w', version: '7.0', db_name: 'd', db_user: 'u', db_host: 'localhost',
  site_url: '', admin_url: '', plugins, themes: [], updated_at: '',
  health: { ssl: true, debug: false, core_update: '', plugin_updates: updates, theme_updates: 0, php_version: '' },
  permissions: { wp_config: '', wp_content: '', uploads: '', htaccess: '', owner: '', writable: true },
});

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchWPSites.mockResolvedValue([]);
  apiMocks.fetchDomains.mockResolvedValue([{ host: 'wp.example', type: 'php', aliases: null }]);
  apiMocks.fetchDBStatus.mockResolvedValue({ installed: true, running: true });
  apiMocks.fetchDockerDBs.mockResolvedValue({ containers: [] });
  apiMocks.installWordPress.mockResolvedValue({ status: 'running' });
  apiMocks.wpSecurityStatus.mockResolvedValue(null);
  apiMocks.wpListUsers.mockResolvedValue([]);
});
afterEach(() => { vi.useRealTimers(); });

// F73172: without a native server the list shows the Docker database, but the
// request still named "localhost".
describe('WordPress install database host', () => {
  const docker = { containers: [{ name: 'db1', engine: 'mariadb', port: 3307, running: true }] };
  it('installs into the database the list shows', async () => {
    apiMocks.fetchDBStatus.mockResolvedValue({ installed: false, running: false });
    apiMocks.fetchDockerDBs.mockResolvedValue(docker);
    await mount();
    expect(screen.getByRole('option', { name: /db1/ })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: /localhost \(Native/ })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /install wordpress/i }));
    await flush();
    expect(apiMocks.installWordPress).toHaveBeenCalledWith('wp.example', '127.0.0.1:3307');
  });
  it('control: keeps localhost when the native server runs', async () => {
    apiMocks.fetchDockerDBs.mockResolvedValue(docker);
    await mount();
    fireEvent.click(screen.getByRole('button', { name: /install wordpress/i }));
    await flush();
    expect(apiMocks.installWordPress).toHaveBeenCalledWith('wp.example', 'localhost');
  });
});

// F73173: one failed status request ended the poll without a word; the result
// panel holds the only copy of the database password on this page.
describe('WordPress install status polling', () => {
  it('survives a failed poll and shows the credentials', async () => {
    vi.useFakeTimers();
    await mount();
    apiMocks.fetchWPInstallStatus
      .mockResolvedValueOnce({ status: 'running', domain: 'wp.example' })
      .mockRejectedValueOnce(new Error('blip'))
      .mockResolvedValue({ status: 'done', domain: 'wp.example', db_pass: 's3cret' });
    fireEvent.click(screen.getByRole('button', { name: /install wordpress/i }));
    await flush();
    for (let i = 0; i < 3; i++) await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(screen.getByText('s3cret')).toBeInTheDocument();
  });
  it('gives up with an error after repeated failures', async () => {
    vi.useFakeTimers();
    await mount();
    apiMocks.fetchWPInstallStatus.mockRejectedValue(new Error('gone'));
    fireEvent.click(screen.getByRole('button', { name: /install wordpress/i }));
    await flush();
    await act(async () => { await vi.advanceTimersByTimeAsync(30000); });
    expect(screen.getByText(/lost contact.*gone/i)).toBeInTheDocument();
    expect(apiMocks.fetchWPInstallStatus.mock.calls.length).toBeLessThan(10);
  });
});

// F73177: the reload after an action replaced the open site with the plain
// list entry, so the other plugins' update buttons vanished.
describe('WordPress site list reload', () => {
  const listed = site([]);
  const detailed = site([
    { name: 'akismet', status: 'active', version: '1', update: '2' },
    { name: 'jetpack', status: 'active', version: '1', update: '2' },
  ], 2);
  it('keeps the plugin details of the open site after an action', async () => {
    apiMocks.fetchWPSites.mockResolvedValue([listed]);
    apiMocks.fetchWPSiteDetail.mockResolvedValue(detailed);
    apiMocks.wpPluginAction.mockResolvedValue({});
    await mount();
    fireEvent.click(screen.getByText('wp.example'));
    await flush();
    expect(screen.getByText('jetpack')).toBeInTheDocument(); // control
    fireEvent.click(screen.getAllByRole('button', { name: 'Update' })[0]);
    await flush(); await flush();
    expect(apiMocks.wpPluginAction).toHaveBeenCalledTimes(1);
    expect(screen.getByText('jetpack')).toBeInTheDocument();
  });
  it('does not call a failed load "no sites"', async () => {
    apiMocks.fetchWPSites.mockRejectedValue(new Error('list failed'));
    await mount();
    expect(screen.queryByText(/No WordPress sites found/)).toBeNull();
    expect(screen.getByText(/list failed/)).toBeInTheDocument();
  });
});
