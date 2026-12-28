import { expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import PHPConfig from '@/pages/PHPConfig';
import { ConfirmContext } from '@/components/useConfirm';

const api = vi.hoisted(() => ({ fetchPHP: vi.fn(), fetchPHPConfig: vi.fn(), fetchPHPConfigRaw: vi.fn(), updatePHPConfigKey: vi.fn(), savePHPConfigRaw: vi.fn(), restartPHP: vi.fn() }));
vi.mock('@/lib/api', () => api);
const flush = () => act(async () => {});

// F73511: a preset (or Save) that failed half way left the form on the old
// values and "No changes", although the settings before the failure were in
// php.ini already.
it.each(['preset', 'save'])('shows what a failed %s stored', async how => {
  const ini: Record<string, string> = { memory_limit: '128M', max_execution_time: '30' };
  Object.values(api).forEach(fn => fn.mockReset());
  api.fetchPHP.mockResolvedValue([{ version: '8.3.2', sapi: 'fpm', disabled: false }]);
  api.fetchPHPConfig.mockImplementation(async () => ({ ...ini }));
  api.fetchPHPConfigRaw.mockResolvedValue({ content: '; ini' });
  api.updatePHPConfigKey.mockImplementation(async (_: string, k: string, v: string) => {
    if (k === 'max_execution_time') throw new Error('disk full');
    ini[k] = v;
    return { status: 'ok' };
  });
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><PHPConfig /></ConfirmContext.Provider>);
  await flush();
  if (how === 'preset') {
    fireEvent.click(screen.getByRole('button', { name: /Laravel/ }));
  } else {
    fireEvent.change(screen.getByDisplayValue('128M'), { target: { value: '512M' } });
    fireEvent.change(screen.getByDisplayValue('30'), { target: { value: '120' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save 2 changes' }));
  }
  await flush(); await flush();
  expect(screen.getByText('disk full')).toBeInTheDocument();
  expect(ini.memory_limit).toBe('512M'); // control: the first one was stored
  expect(screen.queryByDisplayValue('512M')).not.toBeNull();
  // Only the setting that was not stored is still to be saved.
  expect(screen.getByRole('button', { name: how === 'preset' ? 'No changes' : 'Save 1 change' })).toBeInTheDocument();
});
