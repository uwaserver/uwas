import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Setup from './Setup';

const apiMocks = vi.hoisted(() => ({
  fetchPackages: vi.fn(),
  fetchPHP: vi.fn(),
  fetchTasks: vi.fn(),
  startSetupInstall: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchPackages.mockResolvedValue([{ id: 'mariadb', name: 'MariaDB', description: '', category: 'Database', installed: false, required: true }]);
  apiMocks.fetchPHP.mockResolvedValue([]);
  apiMocks.fetchTasks.mockResolvedValue([]);
});

// F73176: a refused install request left "Installing... Working..." for ever,
// with no button to go back or try again.
it('returns to the review step when the install request is refused', async () => {
  apiMocks.startSetupInstall.mockRejectedValueOnce(new Error('PIN required'));
  render(<Setup />);
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Next' }));
  await flush();
  fireEvent.click(screen.getByRole('button', { name: /^Install \d+$/ }));
  await flush();
  expect(screen.getByText('PIN required')).toBeInTheDocument(); // control
  expect(screen.queryByText('Working...')).toBeNull();

  // The selection is kept and a second try goes through.
  // The server lists a task before it answers the install request.
  apiMocks.fetchTasks.mockResolvedValue([{ id: 't1', status: 'queued' }]);
  apiMocks.startSetupInstall.mockResolvedValue({ items: [{ type: 'package', id: 'mariadb', name: 'MariaDB', task_id: 't1' }] });
  fireEvent.click(screen.getByRole('button', { name: /^Install \d+$/ }));
  await flush();
  expect(apiMocks.startSetupInstall).toHaveBeenCalledTimes(2);
  expect(screen.getByText('Working...')).toBeInTheDocument();
  expect(screen.queryByText('PIN required')).toBeNull();
});
