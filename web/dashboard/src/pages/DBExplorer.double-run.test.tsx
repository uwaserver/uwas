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

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const editor = () => screen.getByPlaceholderText('Enter SQL query...') as HTMLTextAreaElement;
const table = (name: string) => ({ name, rows: '1', data_size: '1 KB', engine: 'InnoDB' });

describe('DBExplorer', () => {
  beforeEach(async () => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDatabases.mockResolvedValue([{ name: 'shop' }]);
    apiMocks.fetchDBTables.mockResolvedValue([table('users'), table('orders')]);
    apiMocks.fetchDBColumns.mockResolvedValue([{ name: 'order_no', type: 'int', nullable: 'NO', key: '', default: '', extra: '' }]);
    render(<DBExplorer />);
    await flush();
  });

  it('runs a statement once when Ctrl+Enter is pressed again meanwhile (F73698)', async () => {
    let done: (v: unknown) => void = () => {};
    apiMocks.runDBWrite.mockImplementation(() => new Promise(r => { done = r; }));
    fireEvent.click(screen.getByRole('tab', { name: /write/i }));
    fireEvent.change(editor(), { target: { value: 'INSERT INTO t VALUES (1)' } });
    const press = () => fireEvent.keyDown(editor(), { key: 'Enter', ctrlKey: true });
    press();
    expect(apiMocks.runDBWrite).toHaveBeenCalledTimes(1); // control
    press();
    expect(apiMocks.runDBWrite).toHaveBeenCalledTimes(1);
    done({ statement: 'INSERT', affected: 1, rows: [] });
    await flush();
    press();
    expect(apiMocks.runDBWrite).toHaveBeenCalledTimes(2); // afterwards it runs again
  });

  it('shows the structure of a table picked after a query, not the old rows (F73699)', async () => {
    const pick = async (name: string) => {
      fireEvent.click(screen.getByText(name));
      fireEvent.click(screen.getAllByText('SELECT *').at(-1)!);
      await flush();
    };
    await pick('users');
    expect(screen.getByText('Table Structure: users')).toBeTruthy(); // control
    apiMocks.runDBQuery.mockResolvedValue({ columns: ['login'], rows: [['ann']], count: 1 });
    fireEvent.click(screen.getByRole('button', { name: /execute query/i }));
    await flush();
    expect(screen.getByText('ann')).toBeTruthy();
    await pick('orders');
    expect(editor().value).toContain('orders');
    expect(screen.queryByText('ann')).toBeNull();
    expect(screen.getByText('Table Structure: orders')).toBeTruthy();
  });
});
