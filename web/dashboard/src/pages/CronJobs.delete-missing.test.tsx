import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import CronJobs from './CronJobs';
import { ConfirmContext } from '@/components/useConfirm';

// F73226: deleting a job that somebody else already removed is refused by the
// server; the page has to say so and drop the stale row.

const apiMocks = vi.hoisted(() => ({
  fetchCronJobs: vi.fn(), addCronJob: vi.fn(), deleteCronJob: vi.fn(), fetchDomains: vi.fn(),
  fetchCronMonitor: vi.fn(), executeCron: vi.fn(), fetchFeatures: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchCronJobs.mockResolvedValueOnce([{ schedule: '0 3 * * *', command: 'backup.sh' }]).mockResolvedValue([]);
  apiMocks.fetchDomains.mockResolvedValue([]);
  apiMocks.fetchFeatures.mockResolvedValue({});
  apiMocks.fetchCronMonitor.mockResolvedValue([]);
});

const deleteRow = async () => {
  render(
    <ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><CronJobs /></ConfirmContext.Provider>,
  );
  await flush();
  expect(screen.getByText('backup.sh')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: 'Delete' })); await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Yes' })); await flush();
};

it('control: a deleted job leaves the list', async () => {
  apiMocks.deleteCronJob.mockResolvedValue({ status: 'removed' });
  await deleteRow();
  expect(screen.queryByText('backup.sh')).toBeNull();
});

it('a job that is already gone is reported and leaves the list', async () => {
  apiMocks.deleteCronJob.mockRejectedValue(new Error('cron job not found'));
  await deleteRow();
  expect(screen.getByText('cron job not found')).toBeTruthy();
  expect(screen.queryByText('backup.sh')).toBeNull();
});
