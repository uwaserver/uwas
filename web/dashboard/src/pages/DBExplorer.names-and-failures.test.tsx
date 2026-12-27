import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import DBExplorer from './DBExplorer';

const apiMocks = vi.hoisted(() => ({
  fetchDatabases: vi.fn(),
  fetchDBTables: vi.fn(),
  fetchDBColumns: vi.fn(),
  runDBQuery: vi.fn(),
  runDBWrite: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});
const table = (name: string) => ({ name, rows: '1', data_size: '1 KB', engine: 'InnoDB' });
const editor = () => screen.getByPlaceholderText('Enter SQL query...') as HTMLTextAreaElement;
const selectStar = async (name: string) => {
  if (!screen.queryByText('SELECT *')) fireEvent.click(screen.getByText(name));
  fireEvent.click(screen.getAllByText('SELECT *')[0]);
  await flush();
};

describe('DBExplorer', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDatabases.mockResolvedValue([{ name: 'db1' }, { name: 'db2' }]);
    apiMocks.fetchDBColumns.mockResolvedValue([]);
  });

  // F73202: `SELECT * FROM order` and `... FROM my-table` are syntax errors.
  it.each([['users', '`users`'], ['order', '`order`'], ['my-table', '`my-table`'], ['a`b', '`a``b`']])(
    'quotes the table name %s', async (name, quoted) => {
      apiMocks.fetchDBTables.mockResolvedValue([table(name)]);
      render(<DBExplorer />); await flush();
      await selectStar(name);
      console.log(`EXPECTED: ${quoted} ACTUAL: ${editor().value}`);
      expect(editor().value).toBe(`SELECT * FROM ${quoted} LIMIT 100`);
    });

  // F73203: when db2's tables cannot be read, db1's stayed listed under db2.
  it('does not list the previous database\'s tables after a failed load', async () => {
    apiMocks.fetchDBTables.mockImplementation((db: string) =>
      db === 'db1' ? Promise.resolve([table('only_in_db1')]) : Promise.reject(new Error('gone')));
    render(<DBExplorer />); await flush();
    expect(screen.getByText('only_in_db1')).toBeTruthy(); // control
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'db2' } });
    await flush();
    expect(screen.getByText('gone')).toBeTruthy();
    expect(screen.queryByText('only_in_db1')).toBeNull();
  });

  it('does not show one table\'s columns as the structure of another', async () => {
    apiMocks.fetchDBTables.mockResolvedValue([table('t_one'), table('t_two')]);
    apiMocks.fetchDBColumns.mockImplementation((_: string, t: string) =>
      t === 't_one' ? Promise.resolve([{ name: 'col_one', type: 'int', nullable: 'NO', key: '', default: '', extra: '' }]) : Promise.reject(new Error('no columns')));
    render(<DBExplorer />); await flush();
    fireEvent.click(screen.getByText('t_one'));
    fireEvent.click(screen.getByText('t_two'));
    fireEvent.click(screen.getAllByText('SELECT *')[0]); await flush();
    expect(screen.getByText('col_one')).toBeTruthy(); // control
    fireEvent.click(screen.getAllByText('SELECT *')[1]); await flush();
    expect(screen.queryByText('col_one')).toBeNull();
  });
});
