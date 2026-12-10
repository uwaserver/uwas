import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import DBExplorer from './DBExplorer';

// #183: the explorer can run one write statement (behind the PIN, enforced by
// the server) and shows the affected-row count.

const apiMocks = vi.hoisted(() => ({
  fetchDatabases: vi.fn(),
  fetchDBTables: vi.fn(),
  fetchDBColumns: vi.fn(),
  runDBQuery: vi.fn(),
  runDBWrite: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

describe('DBExplorer write mode', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDatabases.mockResolvedValue([{ name: 'shop' }]);
    apiMocks.fetchDBTables.mockResolvedValue([]);
    apiMocks.fetchDBColumns.mockResolvedValue([]);
  });

  async function typeStatement(sql: string) {
    render(<DBExplorer />);
    await flush();
    fireEvent.click(screen.getByRole('tab', { name: /write/i }));
    fireEvent.change(screen.getByPlaceholderText('Enter SQL query...'), { target: { value: sql } });
  }

  it('sends the statement to the write endpoint and reports affected rows', async () => {
    apiMocks.runDBWrite.mockResolvedValue({ statement: 'UPDATE', affected: 2, rows: [] });
    await typeStatement("UPDATE wp_options SET option_value='x' WHERE option_name IN ('siteurl','home')");
    fireEvent.click(screen.getByRole('button', { name: /execute write/i }));
    await flush();

    expect(apiMocks.runDBWrite).toHaveBeenCalledWith('shop', "UPDATE wp_options SET option_value='x' WHERE option_name IN ('siteurl','home')");
    expect(apiMocks.runDBQuery).not.toHaveBeenCalled();
    expect(screen.getByText('UPDATE: 2 rows affected.')).toBeTruthy();
    // The table list is refreshed after a write.
    expect(apiMocks.fetchDBTables).toHaveBeenCalledTimes(2);
  });

  it('shows the output rows of a maintenance statement', async () => {
    apiMocks.runDBWrite.mockResolvedValue({
      statement: 'OPTIMIZE TABLE', affected: -1, rows: [['shop.wp_posts', 'optimize', 'status', 'OK']],
    });
    await typeStatement('OPTIMIZE TABLE wp_posts');
    fireEvent.click(screen.getByRole('button', { name: /execute write/i }));
    await flush();
    expect(screen.getByText('OPTIMIZE TABLE done.')).toBeTruthy();
    expect(screen.getByText('shop.wp_posts')).toBeTruthy();
  });

  it('shows the server refusal', async () => {
    apiMocks.runDBWrite.mockRejectedValue(new Error('the statement refers to "blog", which is another database'));
    await typeStatement('INSERT INTO t SELECT * FROM blog.wp_users');
    fireEvent.click(screen.getByRole('button', { name: /execute write/i }));
    await flush();
    expect(screen.getByText(/another database/)).toBeTruthy();
  });

  it('read mode still uses the read-only query endpoint', async () => {
    apiMocks.runDBQuery.mockResolvedValue({ columns: ['a'], rows: [['1']], count: 1 });
    render(<DBExplorer />);
    await flush();
    fireEvent.click(screen.getByRole('button', { name: /execute query/i }));
    await flush();
    expect(apiMocks.runDBQuery).toHaveBeenCalled();
    expect(apiMocks.runDBWrite).not.toHaveBeenCalled();
  });
});
