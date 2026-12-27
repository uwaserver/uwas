import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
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
const table = (name: string) => ({ name, rows: '1', data_size: '1 KB', engine: 'InnoDB' });

describe('Database page', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => { if (vi.isMockFunction(fn)) fn.mockReset(); });
    apiMocks.getAuthHeaders.mockImplementation(() => ({}));
    apiMocks.fetchDBStatus.mockResolvedValue({ backend: 'mariadb', installed: true, running: true, version: '10' });
    apiMocks.fetchDatabases.mockResolvedValue([{ name: 'db1', user: 'u', host: 'h' }, { name: 'db2', user: 'u', host: 'h' }]);
    apiMocks.fetchDBUsers.mockResolvedValue([]);
    apiMocks.fetchDockerDBs.mockResolvedValue({ docker: false, version: '', containers: [] });
    apiMocks.fetchDBColumns.mockResolvedValue([]);
  });
  afterEach(() => vi.useRealTimers());

  describe('container databases (F73204)', () => {
    // Every row offers a Drop button for the container that is open, so a list
    // of another container's databases aims it at the wrong one.
    const gates: Record<string, { resolve: (v: unknown) => void; reject: (e: unknown) => void }> = {};
    const open = async (name: string) => {
      const row = screen.getByText(`uwas-db-${name}`).closest('tr')!;
      fireEvent.click(row.querySelectorAll('button')[0]);
      await flush();
    };
    beforeEach(async () => {
      const c = (name: string, port: number) => ({ id: name, name: `uwas-db-${name}`, engine: 'mariadb', port, running: true, image: 'mariadb', status: 'Up' });
      apiMocks.fetchDockerDBs.mockResolvedValue({ docker: true, version: '1', containers: [c('one', 3307), c('two', 3308)] });
      apiMocks.fetchDockerDBDatabases.mockImplementation((n: string) => new Promise((resolve, reject) => { gates[n] = { resolve, reject }; }));
      renderPage(); await flush();
      await open('one');
    });

    it('does not show them under another container while that one loads or fails', async () => {
      await act(async () => gates.one.resolve([{ name: 'shop_of_one' }]));
      expect(screen.getByText('shop_of_one')).toBeTruthy(); // control
      await open('two');
      console.log('EXPECTED: shop_of_one not listed under container two ACTUAL:', !!screen.queryByText('shop_of_one'));
      expect(screen.queryByText('shop_of_one')).toBeNull();
      await act(async () => gates.two.reject(new Error('container restarting')));
      expect(screen.getByText(/container restarting/)).toBeTruthy();
      expect(screen.queryByText('No databases yet.')).toBeNull();
    });

    it('drops a late answer for the container opened before', async () => {
      await open('two');
      await act(async () => gates.two.resolve([{ name: 'shop_of_two' }]));
      expect(screen.getByText('shop_of_two')).toBeTruthy(); // control
      await act(async () => gates.one.resolve([{ name: 'shop_of_one' }]));
      expect(screen.queryByText('shop_of_one')).toBeNull();
      expect(screen.getByText('shop_of_two')).toBeTruthy();
    });
  });

  describe('SQL Explorer tab', () => {
    const editor = () => screen.getByPlaceholderText(/SELECT \* FROM users/) as HTMLTextAreaElement;
    const start = async () => {
      renderPage(); await flush();
      fireEvent.click(screen.getByText('SQL Explorer')); await flush();
    };
    const pick = async (db: string) => {
      fireEvent.change(screen.getByRole('combobox'), { target: { value: db } });
      await flush();
    };

    it('quotes the table name (F73202)', async () => {
      apiMocks.fetchDBTables.mockResolvedValue([table('order')]);
      await start(); await pick('db1');
      fireEvent.click(screen.getByText('order')); await flush();
      expect(editor().value).toBe('SELECT * FROM `order`');
    });

    it('ignores late tables, columns and rows of the database selected before (F73203)', async () => {
      const gates: Record<string, (v: unknown) => void> = {};
      const gated = (key: string) => new Promise(resolve => { gates[key] = resolve; });
      apiMocks.fetchDBTables.mockImplementation((db: string) => db === 'db1' ? Promise.resolve([table('t_db1')]) : gated('tables2'));
      apiMocks.fetchDBColumns.mockImplementation(() => gated('columns1'));
      apiMocks.runDBQuery.mockImplementation(() => gated('rows1'));
      await start(); await pick('db1');
      fireEvent.click(screen.getByText('t_db1')); await flush();
      fireEvent.click(screen.getByRole('button', { name: /run/i })); await flush();
      await pick('db2');
      expect(screen.queryByText('t_db1')).toBeNull();
      await act(async () => {
        gates.columns1([{ name: 'col_db1', type: 'int', nullable: 'NO', key: '', default: '', extra: '' }]);
        gates.rows1({ columns: ['c'], rows: [['row_db1']], count: 1 });
      });
      expect(screen.queryByText('col_db1')).toBeNull();
      expect(screen.queryByText('row_db1')).toBeNull();
      await act(async () => gates.tables2([table('t_db2')]));
      expect(screen.getByText('t_db2')).toBeTruthy(); // control
    });

    it('says why the tables are missing instead of "No tables" (F73203)', async () => {
      apiMocks.fetchDBTables.mockRejectedValue(new Error('server has gone away'));
      await start(); await pick('db1');
      expect(screen.getByText(/server has gone away/)).toBeTruthy();
      expect(screen.queryByText('No tables')).toBeNull();
    });
  });

  // F73205: one failed poll ended the progress without a word.
  it('follows the installation past a failed status request', async () => {
    vi.useFakeTimers();
    apiMocks.fetchDBStatus.mockResolvedValue({ backend: '', installed: false, running: false, version: '' });
    apiMocks.installDatabase.mockResolvedValue({ status: 'started', task_id: 't1' });
    apiMocks.fetchTask.mockRejectedValueOnce(new Error('blip')).mockResolvedValue({ id: 't1', status: 'error', error: 'dpkg was interrupted' });
    renderPage(); await flush();
    fireEvent.click(screen.getByRole('button', { name: /install/i })); await flush();
    expect(screen.getByText(/installation started/i)).toBeTruthy(); // control
    await act(async () => { await vi.advanceTimersByTimeAsync(6100); });
    console.log('EXPECTED: 2 polls and the error ACTUAL:', apiMocks.fetchTask.mock.calls.length);
    expect(screen.getByText(/dpkg was interrupted/)).toBeTruthy();
  });

  it('says so when the installation status stays unreachable (F73205)', async () => {
    vi.useFakeTimers();
    apiMocks.fetchDBStatus.mockResolvedValue({ backend: '', installed: false, running: false, version: '' });
    apiMocks.installDatabase.mockResolvedValue({ status: 'started', task_id: 't1' });
    apiMocks.fetchTask.mockRejectedValue(new Error('server down'));
    renderPage(); await flush();
    fireEvent.click(screen.getByRole('button', { name: /install/i })); await flush();
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(screen.getByText(/server down/)).toBeTruthy();
    expect(apiMocks.fetchTask.mock.calls.length).toBeLessThan(10);
  });
});
