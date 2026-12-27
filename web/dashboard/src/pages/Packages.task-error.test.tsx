import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Packages from './Packages';
import { ConfirmContext } from '@/components/useConfirm';

// F73142: an install or remove that failed on the server was never reported:
// the page waited two minutes and then said it "may still be running".

const apiMocks = vi.hoisted(() => ({
  fetchPackages: vi.fn(), installPackage: vi.fn(), removePackage: vi.fn(), fetchTasks: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = { confirmAction: vi.fn(), promptText: vi.fn() };
const pkg = (installed: boolean) => ({
  id: 'redis', name: 'Redis', description: 'cache', installed, category: 'Performance', required: false, can_remove: true,
});
const task = (action: string, status: string, error?: string, id = 't1') =>
  ({ id, type: 'package', name: 'Redis', action, status, error, output: '', created_at: '' });

const flush = () => act(async () => {});
const tick = () => act(async () => { await vi.advanceTimersByTimeAsync(3_000); });

async function open(installed: boolean) {
  apiMocks.fetchPackages.mockResolvedValue([pkg(installed)]);
  render(<ConfirmContext.Provider value={confirmValue}><Packages /></ConfirmContext.Provider>);
  await flush();
}

describe('Packages: a failed task', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    vi.useFakeTimers();
    confirmValue.confirmAction.mockResolvedValue(true);
    apiMocks.fetchTasks.mockResolvedValue([]);
    apiMocks.installPackage.mockResolvedValue({ status: 'installing', package: 'Redis', task_id: 't1' });
    apiMocks.removePackage.mockResolvedValue({ status: 'removeing', package: 'Redis', task_id: 't1' });
  });
  afterEach(() => { vi.useRealTimers(); });

  for (const action of ['install', 'remove'] as const) {
    it(`reports why the ${action} failed and frees the buttons`, async () => {
      await open(action === 'remove');
      fireEvent.click(screen.getByRole('button', { name: new RegExp(action, 'i') }));
      await flush();
      apiMocks.fetchTasks.mockResolvedValue([task(action, 'running')]);
      await tick();
      expect((screen.getByRole('button', { name: /installing|removing/i }) as HTMLButtonElement).disabled).toBe(true);
      console.log('CONTROL OK: the page waits while the task runs');
      apiMocks.fetchTasks.mockResolvedValue([task(action, 'error', 'E: dpkg was interrupted')]);
      await tick();
      console.log('EXPECTED: the task error is shown on the next poll');
      console.log('ACTUAL: shown=' + !!screen.queryByText(/dpkg was interrupted/));
      expect(screen.getByText(/dpkg was interrupted/)).toBeTruthy();
      expect((screen.getByRole('button', { name: new RegExp(`^\\s*${action}`, 'i') }) as HTMLButtonElement).disabled).toBe(false);
      await act(async () => { await vi.advanceTimersByTimeAsync(130_000); });
      expect(screen.queryByText(/did not complete within 2 minutes/)).toBeNull();
    });
  }

  it('ignores the error of an earlier task and still reports success', async () => {
    await open(false);
    apiMocks.fetchTasks.mockResolvedValue([task('install', 'error', 'old failure', 't0'), task('install', 'running')]);
    fireEvent.click(screen.getByRole('button', { name: /install/i })); await flush();
    await tick();
    expect(screen.queryByText(/old failure/)).toBeNull();
    apiMocks.fetchPackages.mockResolvedValue([pkg(true)]);
    await tick();
    expect(screen.getByText('Redis installed!')).toBeTruthy();
  });

  it('keeps waiting when the task list cannot be read', async () => {
    await open(false);
    fireEvent.click(screen.getByRole('button', { name: /install/i })); await flush();
    apiMocks.fetchTasks.mockRejectedValueOnce(new Error('502'));
    await tick();
    apiMocks.fetchPackages.mockResolvedValue([pkg(true)]);
    await tick();
    expect(screen.getByText('Redis installed!')).toBeTruthy();
  });
});
