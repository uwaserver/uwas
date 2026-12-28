import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import Setup from './Setup';

// F73431: the server keeps install tasks in memory. After a restart it no
// longer knows them, and the wizard waited at "Working..." for ever.

const api = vi.hoisted(() => ({
  fetchPackages: vi.fn(), fetchPHP: vi.fn(), fetchTasks: vi.fn(), startSetupInstall: vi.fn(),
}));
vi.mock('@/lib/api', () => api);

const pkg = (id: string, name: string) => ({
  id, name, description: '', category: 'Database', installed: false, version: '1', required: true, recommended: true,
});
const flush = () => act(async () => {});
const tick = (ms = 1_600) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

beforeEach(async () => {
  vi.useFakeTimers();
  Object.values(api).forEach(fn => fn.mockReset());
  api.fetchPackages.mockResolvedValue([pkg('mariadb', 'MariaDB'), pkg('redis', 'Redis')]);
  api.fetchPHP.mockResolvedValue([]);
  api.startSetupInstall.mockResolvedValue({ items: [
    { type: 'package', id: 'mariadb', name: 'MariaDB', task_id: 't1' },
    { type: 'package', id: 'redis', name: 'Redis', task_id: 't2' },
  ] });
  api.fetchTasks.mockResolvedValue([{ id: 't1', status: 'done' }, { id: 't2', status: 'running' }]);
  render(<Setup />);
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Next' }));
  await flush();
  fireEvent.click(screen.getByRole('button', { name: /^Install \d+$/ }));
  await flush();
});
afterEach(() => { vi.useRealTimers(); });

it('ends with a reason when the server no longer knows the task', async () => {
  expect(screen.getByText('Working...')).toBeTruthy(); // control
  api.fetchTasks.mockResolvedValue([]);
  await tick();
  expect(screen.queryByText('Working...')).toBeNull();
  // The finished one stays finished; only the running one was lost.
  expect(screen.getAllByText(/restarted/)).toHaveLength(1);
  const polls = api.fetchTasks.mock.calls.length;
  await tick(10_000);
  expect(api.fetchTasks.mock.calls.length).toBe(polls);
});

it('control: a poll that fails while the server is down keeps waiting', async () => {
  api.fetchTasks.mockRejectedValue(new Error('network error'));
  await tick();
  expect(screen.getByText('Working...')).toBeTruthy();
  expect(screen.queryByText(/restarted/)).toBeNull();
});
