import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Database from './Database';
import { ConfirmContext } from '@/components/useConfirm';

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

// F73697: the user and password of a new container database stayed on screen
// under every other container that was opened. F73698: Enter created twice.
describe('Database page, created databases', () => {
  const c = (name: string, port: number) => ({ id: name, name: `uwas-db-${name}`, engine: 'mariadb', port, running: true, image: 'mariadb', status: 'Up' });
  const open = async (name: string) => {
    fireEvent.click(screen.getByText(`uwas-db-${name}`).closest('tr')!.querySelectorAll('button')[0]);
    await flush();
  };
  beforeEach(async () => {
    Object.values(apiMocks).forEach(fn => { if (vi.isMockFunction(fn)) fn.mockReset(); });
    apiMocks.getAuthHeaders.mockImplementation(() => ({}));
    apiMocks.fetchDBStatus.mockResolvedValue({ backend: 'mariadb', installed: true, running: true, version: '10' });
    apiMocks.fetchDatabases.mockResolvedValue([]);
    apiMocks.fetchDBUsers.mockResolvedValue([]);
    apiMocks.fetchDockerDBs.mockResolvedValue({ docker: true, version: '1', containers: [c('one', 3307), c('two', 3308)] });
    apiMocks.fetchDockerDBDatabases.mockResolvedValue([]);
    apiMocks.createDockerDBDatabase.mockResolvedValue({ name: 'shop', user: 'shop', password: 's3cret', host: '%' });
    apiMocks.removeDockerDB.mockResolvedValue({ status: 'ok' });
    renderPage(); await flush();
  });

  const createInOne = async () => {
    await open('one');
    const input = screen.getByPlaceholderText('new_database');
    fireEvent.change(input, { target: { value: 'shop' } });
    fireEvent.click(input.parentElement!.querySelector('button')!);
    await flush();
  };

  it('shows the password under its own container only', async () => {
    await createInOne();
    expect(screen.getByText('s3cret')).toBeTruthy(); // control
    await open('two');
    expect(screen.queryByText('s3cret')).toBeNull();
    await open('one');
    expect(screen.getByText('s3cret')).toBeTruthy(); // it is shown only once
  });

  it('forgets the password with the container', async () => {
    await createInOne();
    fireEvent.click([...screen.getByText('uwas-db-one').closest('tr')!.querySelectorAll('button')].at(-1)!);
    fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    await flush();
    expect(apiMocks.removeDockerDB).toHaveBeenCalledWith('one');
    expect(screen.queryByText('s3cret')).toBeNull();
  });

  it('a second Enter does not create again while the first is running', async () => {
    apiMocks.createDatabase.mockImplementation(() => new Promise(() => {}));
    const input = screen.getByPlaceholderText('my_database');
    fireEvent.change(input, { target: { value: 'blog' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(apiMocks.createDatabase).toHaveBeenCalledTimes(1); // control
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(apiMocks.createDatabase).toHaveBeenCalledTimes(1);
  });
});
