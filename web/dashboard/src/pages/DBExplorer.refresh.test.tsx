import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import DBExplorer from './DBExplorer';

// F73358: Refresh read the database names only: a table made elsewhere never
// appeared, an old error stayed, and a dropped database stayed selected.

const apiMocks = vi.hoisted(() => ({ fetchDatabases: vi.fn(), fetchDBTables: vi.fn(), fetchDBColumns: vi.fn(), runDBQuery: vi.fn(), runDBWrite: vi.fn() }));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});
const table = (name: string) => ({ name, rows: '1', data_size: '1 KB', engine: 'InnoDB' });
const refresh = async () => { fireEvent.click(screen.getByRole('button', { name: 'Refresh' })); await flush(); };
const selected = () => (screen.getByRole('combobox') as HTMLSelectElement).value;

describe('DBExplorer Refresh', () => {
  beforeEach(async () => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDatabases.mockResolvedValue([{ name: 'db1' }, { name: 'db2' }]);
    apiMocks.fetchDBTables.mockResolvedValue([table('old_table')]);
  });

  it('shows a table created elsewhere and keeps the selection', async () => {
    render(<DBExplorer />); await flush();
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'db2' } }); await flush();
    apiMocks.fetchDBTables.mockResolvedValue([table('old_table'), table('new_table')]);
    await refresh();
    expect(selected()).toBe('db2'); // control
    expect(screen.queryByText('new_table')).not.toBeNull();
  });

  it('clears the error once the load works', async () => {
    apiMocks.fetchDBTables.mockRejectedValueOnce(new Error('server gone away'));
    render(<DBExplorer />); await flush();
    expect(screen.queryByText('server gone away')).not.toBeNull(); // control
    await refresh();
    expect(screen.queryByText('server gone away')).toBeNull();
  });

  it('leaves a database that no longer exists', async () => {
    render(<DBExplorer />); await flush();
    apiMocks.fetchDatabases.mockResolvedValue([{ name: 'db2' }]);
    await refresh();
    expect(selected()).toBe('db2');
    expect(apiMocks.fetchDBTables).toHaveBeenLastCalledWith('db2');
  });
});
