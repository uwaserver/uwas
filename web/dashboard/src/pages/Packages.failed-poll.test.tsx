import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import Packages from './Packages';
import { ConfirmContext } from '@/components/useConfirm';

// F73751: one failed status request ended the watch over an install or remove
// without a word, and two minutes later the page reported it as not finished,
// even when it was. After a page reload the same failure read as the end.

const api = vi.hoisted(() => ({ fetchPackages: vi.fn(), installPackage: vi.fn(), removePackage: vi.fn(), fetchTasks: vi.fn() }));
vi.mock('@/lib/api', () => api);
const pkg = (installed: boolean) => ({ id: 'redis', name: 'Redis', description: 'cache', installed, category: 'Performance', required: false, can_remove: true });
const task = (status: string) => ({ id: 't1', type: 'package', name: 'Redis', action: 'install', status, output: '', created_at: '' });
const flush = () => act(async () => {});
const pass = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
const open = async (installed: boolean) => {
  api.fetchPackages.mockResolvedValue([pkg(installed)]);
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn() }}><Packages /></ConfirmContext.Provider>);
  await flush();
};

beforeEach(() => {
  vi.resetAllMocks();
  vi.useFakeTimers();
  api.fetchTasks.mockResolvedValue([]);
  api.installPackage.mockResolvedValue({ task_id: 't1' });
  api.removePackage.mockResolvedValue({ task_id: 't1' });
});
afterEach(() => { vi.useRealTimers(); });

it.each([['Install', false, 'Redis installed!'], ['Remove', true, 'Redis removed.']])('%s goes on after a failed poll', async (name, installed, done) => {
  await open(installed as boolean);
  fireEvent.click(screen.getByRole('button', { name: name as string }));
  await flush();
  api.fetchPackages.mockRejectedValueOnce(new Error('blip'));
  await pass(3000);
  expect(screen.getByRole('button', { name: /installing|removing/i })).toBeTruthy();
  api.fetchPackages.mockResolvedValue([pkg(!installed)]);
  await pass(3000);
  expect(screen.getByText(done as string)).toBeTruthy();
  await pass(130_000);
  expect(screen.queryByText(/did not complete/)).toBeNull();
});

it('a resumed task goes on after a failed poll', async () => {
  api.fetchTasks.mockResolvedValue([task('running')]);
  await open(false);
  api.fetchTasks.mockRejectedValueOnce(new Error('blip'));
  await pass(3000);
  api.fetchTasks.mockResolvedValue([task('done')]);
  await pass(3000);
  expect(screen.getByText('Redis installed!')).toBeTruthy();
});

it('says so when the server stays away', async () => {
  await open(false);
  fireEvent.click(screen.getByRole('button', { name: 'Install' }));
  await flush();
  api.fetchPackages.mockRejectedValue(new Error('gone'));
  await pass(30_000);
  expect(screen.getByText(/lost contact.*gone/i)).toBeTruthy();
  expect((screen.getByRole('button', { name: 'Install' }) as HTMLButtonElement).disabled).toBe(false);
});
