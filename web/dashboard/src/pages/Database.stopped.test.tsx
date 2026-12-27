import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act, cleanup } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Database from './Database';
import { ConfirmContext } from '@/components/useConfirm';

// #177: a stopped MariaDB is still installed, and a failing database list
// must not blank the status cards.

// ── Mocks ───────────────────────────────────────────────────────────────────

// One vi.fn per value imported by Database.tsx; the four mount-time fetchers
// get resolved defaults in beforeEach, the rest stay inert unless invoked.
// vi.hoisted: vi.mock factories are hoisted above module consts, so the mock
// object must be created in the hoisted phase.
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

vi.mock('@/lib/clipboard', () => ({
  copyText: vi.fn().mockResolvedValue(true),
}));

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

// Flush mount effects + in-flight promise chains without advancing the clock.
const flush = () => act(async () => {});

describe('Database page with MariaDB stopped', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => {
      if (vi.isMockFunction(fn)) fn.mockReset();
    });
    apiMocks.getAuthHeaders.mockImplementation(() => ({}));
    apiMocks.fetchDBStatus.mockResolvedValue({ backend: 'mariadb', installed: true, running: false, version: 'mariadb 10.11' });
    apiMocks.fetchDBUsers.mockResolvedValue([]);
    apiMocks.fetchDockerDBs.mockResolvedValue({ docker: false, containers: [] });
  });

  it('says the service is stopped instead of listing zero databases', async () => {
    apiMocks.fetchDatabases.mockResolvedValue([]);
    renderPage();
    await flush();
    expect(screen.getByText('Start MariaDB')).toBeTruthy();
    expect(screen.queryByText('MariaDB Not Installed')).toBeNull();
    expect(screen.getByText('Databases (stopped)')).toBeTruthy();
    expect(screen.getByText(/MariaDB is stopped, so its databases cannot be listed/)).toBeTruthy();
  });

  it('keeps Installed = Yes when the database list fails', async () => {
    apiMocks.fetchDatabases.mockRejectedValue(new Error('list failed'));
    renderPage();
    await flush();
    expect(screen.getByText('Start MariaDB')).toBeTruthy();
    expect(screen.queryByText('MariaDB Not Installed')).toBeNull();
  });

  // F73246: an unreadable list is not an empty one, and the containers below
  // do not depend on it.
  it('does not call a failed list "no databases", and still loads the containers', async () => {
    apiMocks.fetchDBStatus.mockResolvedValue({ backend: 'mariadb', installed: true, running: true, version: 'mariadb 10.11' });
    apiMocks.fetchDatabases.mockRejectedValue(new Error('Access denied'));
    renderPage();
    await flush();
    expect(screen.getByText('Access denied')).toBeTruthy();
    expect(screen.queryByText(/No databases found/)).toBeNull();
    expect(screen.queryByText('Databases (0)')).toBeNull();
    expect(apiMocks.fetchDockerDBs).toHaveBeenCalledTimes(1);
  });

  // F73247
  it('says Docker is not answering when it is installed', async () => {
    apiMocks.fetchDatabases.mockResolvedValue([]);
    renderPage();
    await flush();
    expect(screen.getByText(/Docker is not installed/)).toBeTruthy(); // control
    cleanup();
    apiMocks.fetchDockerDBs.mockResolvedValue({ docker: false, installed: true, containers: [] });
    renderPage();
    await flush();
    expect(screen.queryByText(/Docker is not installed/)).toBeNull();
    expect(screen.getByText(/Docker is installed but not answering/)).toBeTruthy();
    cleanup();
    apiMocks.fetchDockerDBs.mockRejectedValue(new Error('docker ps: exit status 1'));
    renderPage();
    await flush();
    expect(screen.queryByText(/Docker is not installed/)).toBeNull();
    expect(screen.getByText(/docker ps: exit status 1/)).toBeTruthy();
  });
});
