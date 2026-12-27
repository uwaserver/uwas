import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Database from './Database';
import { ConfirmContext } from '@/components/useConfirm';

// F73214: after "Allow 3306" was confirmed, a refused firewall rule was
// swallowed and the page kept saying only that remote access is enabled.

const apiMocks = vi.hoisted(() => ({
  fetchDBStatus: vi.fn(),
  fetchDatabases: vi.fn(),
  createDatabase: vi.fn(),
  dropDatabase: vi.fn(),
  installDatabase: vi.fn(),
  uninstallDatabase: vi.fn(),
  diagnoseDatabase: vi.fn(),
  fetchDBUsers: vi.fn(),
  changeDBPassword: vi.fn(),
  dropDBUser: vi.fn(),
  configureDBRemoteAccess: vi.fn(),
  exportDatabase: vi.fn(),
  importDatabase: vi.fn(),
  DB_IMPORT_MAX_BYTES: 256 * 1024 * 1024,
  getAuthHeaders: vi.fn(() => ({})),
  startDB: vi.fn(),
  stopDB: vi.fn(),
  restartDB: vi.fn(),
  fetchDockerDBs: vi.fn(),
  createDockerDB: vi.fn(),
  startDockerDB: vi.fn(),
  stopDockerDB: vi.fn(),
  removeDockerDB: vi.fn(),
  fetchDockerDBDatabases: vi.fn(),
  createDockerDBDatabase: vi.fn(),
  dropDockerDBDatabase: vi.fn(),
  fetchFirewall: vi.fn(),
  firewallAllow: vi.fn(),
  fetchDBTables: vi.fn(),
  fetchDBColumns: vi.fn(),
  runDBQuery: vi.fn(),
  fetchTask: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/lib/clipboard', () => ({ copyText: vi.fn().mockResolvedValue(true) }));

const confirmValue = {
  confirmAction: vi.fn().mockResolvedValue(true),
  promptText: vi.fn().mockResolvedValue(null),
};

function renderPage() {
  return render(
    <MemoryRouter initialEntries={['/database']}>
      <ConfirmContext.Provider value={confirmValue}>
        <Database />
      </ConfirmContext.Provider>
    </MemoryRouter>,
  );
}

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

describe('Database remote access firewall rule', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => { if (vi.isMockFunction(fn)) fn.mockReset(); });
    apiMocks.getAuthHeaders.mockImplementation(() => ({}));
    apiMocks.fetchDBStatus.mockResolvedValue({ backend: 'mariadb', installed: true, running: true, version: '10' });
    apiMocks.fetchDatabases.mockResolvedValue([]);
    apiMocks.fetchDBUsers.mockResolvedValue([]);
    apiMocks.fetchDockerDBs.mockResolvedValue({ containers: [], docker: false });
    apiMocks.configureDBRemoteAccess.mockResolvedValue({
      user: 'remote', host: '192.168.1.%', password: 'pw', config_path: '/etc/mysql/x.cnf',
    });
    confirmValue.confirmAction.mockResolvedValue(true);
  });

  async function enable() {
    renderPage();
    await flush();
    fireEvent.change(screen.getByPlaceholderText('remote_user'), { target: { value: 'remote' } });
    fireEvent.click(screen.getByRole('button', { name: /Enable Remote Access/ }));
    await flush();
    await flush();
  }

  it('control: reports the added rule', async () => {
    apiMocks.fetchFirewall.mockResolvedValue({ active: true, backend: 'ufw', rules: [] });
    apiMocks.firewallAllow.mockResolvedValue({ status: 'ok' });
    await enable();
    expect(apiMocks.firewallAllow).toHaveBeenCalledWith('3306', 'tcp', '192.168.1.%');
    expect(screen.getByText(/firewall allow 3306\/tcp from 192\.168\.1\.% added/)).toBeInTheDocument();
  });

  it('reports a rule the firewall refused', async () => {
    apiMocks.fetchFirewall.mockResolvedValue({ active: true, backend: 'ufw', rules: [] });
    apiMocks.firewallAllow.mockRejectedValue(new Error('invalid source address'));
    await enable();
    expect(apiMocks.firewallAllow).toHaveBeenCalledTimes(1);
    expect(screen.getByText(/3306.*invalid source address/)).toBeInTheDocument();
    // The account exists and its password is shown once: it must stay visible.
    expect(screen.getByText('192.168.1.%')).toBeInTheDocument();
  });

  it('stays successful when only the firewall status is unavailable', async () => {
    apiMocks.fetchFirewall.mockRejectedValue(new Error('no firewall'));
    await enable();
    expect(screen.getByText(/Remote MySQL enabled via/)).toBeInTheDocument();
  });
});
