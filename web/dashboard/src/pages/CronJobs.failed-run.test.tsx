import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import CronJobs from './CronJobs';
import { ConfirmContext } from '@/components/useConfirm';

const apiMocks = vi.hoisted(() => ({
  fetchCronJobs: vi.fn(), addCronJob: vi.fn(), deleteCronJob: vi.fn(), fetchDomains: vi.fn(),
  fetchCronMonitor: vi.fn(), executeCron: vi.fn(), fetchFeatures: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchCronJobs.mockResolvedValue([]);
  apiMocks.fetchDomains.mockResolvedValue([]);
  apiMocks.fetchFeatures.mockResolvedValue({});
  apiMocks.fetchCronMonitor.mockResolvedValue([{ domain: 'a.example', command: 'backup.sh', schedule: '* * * * *', success_count: 0, failure_count: 0, consecutive_fail: 0, history: [] }]);
});

const run = async (result: object) => {
  apiMocks.executeCron.mockResolvedValue(result);
  render(
    <ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><CronJobs /></ConfirmContext.Provider>,
  );
  await flush();
  fireEvent.click(screen.getByText('Show')); await flush();
  fireEvent.click(screen.getByRole('button', { name: /run/i })); await flush();
};

it('reports a job that ran', async () => {
  await run({ success: true, exit_code: 0, output: '' });
  expect(screen.getByText('Executed: backup.sh')).toBeTruthy();
});

// F73206: the server answers 200 with success=false for a job that failed, and
// the page showed the green "Executed" message.
it('reports a job that failed as failed', async () => {
  await run({ success: false, exit_code: 127, output: 'sh: backup.sh: not found', error: 'exit status 127' });
  expect(apiMocks.executeCron).toHaveBeenCalledTimes(1); // control
  expect(screen.queryByText('Executed: backup.sh')).toBeNull();
  expect(screen.getByText(/backup\.sh.*127.*not found/)).toBeTruthy();
});
