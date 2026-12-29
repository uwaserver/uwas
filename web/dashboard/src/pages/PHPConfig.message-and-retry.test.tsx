import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import PHPConfig from './PHPConfig';
import { ConfirmContext } from '@/components/useConfirm';

const api = vi.hoisted(() => ({
  fetchPHP: vi.fn(), fetchPHPConfig: vi.fn(), fetchPHPConfigRaw: vi.fn(),
  updatePHPConfigKey: vi.fn(), savePHPConfigRaw: vi.fn(), restartPHP: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
const confirmAction = vi.fn();
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const mount = async () => {
  render(<ConfirmContext.Provider value={{ confirmAction, promptText: vi.fn() }}><PHPConfig /></ConfirmContext.Provider>);
  await flush();
};

beforeEach(() => {
  Object.values(api).forEach(fn => fn.mockReset());
  confirmAction.mockReset();
  api.fetchPHP.mockResolvedValue([{ version: '8.3.2', sapi: 'fpm', disabled: false }]);
  api.fetchPHPConfig.mockResolvedValue({ max_input_vars: '3001' });
  api.fetchPHPConfigRaw.mockResolvedValue({ content: '' });
});
afterEach(() => { vi.useRealTimers(); });

// F73756: the timer of an earlier message took the next one away with it, so an
// error could be gone the moment it appeared.
it('shows an error for its full time after an earlier message', async () => {
  vi.useFakeTimers();
  await mount();
  const restart = async () => { fireEvent.click(screen.getByRole('button', { name: /Restart PHP/ })); await flush(); };
  api.restartPHP.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('cannot restart'));
  await restart();
  expect(screen.getByText('PHP 8.3.2 restarted')).toBeTruthy(); // control
  await act(async () => { await vi.advanceTimersByTimeAsync(3900); });
  await restart();
  await act(async () => { await vi.advanceTimersByTimeAsync(500); });
  expect(screen.getByText('cannot restart')).toBeTruthy();
  await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
  expect(screen.queryByText('cannot restart')).toBeNull();
});

// F73756: Retry after a failed read of php.ini loads the settings again, too,
// and dropped the ones typed meanwhile without asking.
it('Retry asks before it drops typed settings', async () => {
  api.fetchPHPConfigRaw.mockRejectedValue(new Error('busy'));
  await mount();
  fireEvent.change(screen.getByDisplayValue('3001'), { target: { value: '4000' } });
  confirmAction.mockResolvedValueOnce(false);
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  await flush();
  expect(screen.getByDisplayValue('4000')).toBeTruthy();
  confirmAction.mockResolvedValueOnce(true);
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  await flush();
  expect(screen.getByDisplayValue('3001')).toBeTruthy(); // control
});
