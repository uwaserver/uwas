import { beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import PHPConfig from '@/pages/PHPConfig';
import { ConfirmContext } from '@/components/useConfirm';

const api = vi.hoisted(() => ({
  fetchPHP: vi.fn(), fetchPHPConfig: vi.fn(), fetchPHPConfigRaw: vi.fn(),
  updatePHPConfigKey: vi.fn(), savePHPConfigRaw: vi.fn(), restartPHP: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
const flush = () => act(async () => {});
const confirm = { confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) };

let ini: Record<string, string>;
beforeEach(() => {
  Object.values(api).forEach(fn => fn.mockReset());
  ini = { memory_limit: '128M' };
  api.fetchPHP.mockResolvedValue([{ version: '8.3.2', sapi: 'fpm', disabled: false }]);
  api.fetchPHPConfig.mockImplementation(async () => ({ ...ini }));
  api.fetchPHPConfigRaw.mockImplementation(async () => ({ content: Object.entries(ini).map(([k, v]) => `${k} = ${v}`).join('\n') }));
  api.updatePHPConfigKey.mockImplementation(async (_v: string, k: string, v: string) => { ini[k] = v; return { status: 'ok' }; });
  confirm.confirmAction.mockClear();
});
const mount = async () => {
  render(<ConfirmContext.Provider value={confirm}><PHPConfig /></ConfirmContext.Provider>);
  await flush();
};
const openRaw = async () => {
  fireEvent.click(screen.getByRole('button', { name: /Raw php.ini/ }));
  await flush();
  return document.querySelector('textarea') as HTMLTextAreaElement;
};

// F73174: the raw editor kept the php.ini from before a Settings save; saving a
// change there wrote the old settings back.
it('shows the saved settings in the raw editor', async () => {
  await mount();
  expect((await openRaw()).value).toBe('memory_limit = 128M'); // control
  fireEvent.click(screen.getByRole('button', { name: /^Settings$/ }));
  await flush();
  fireEvent.change(screen.getByDisplayValue('128M'), { target: { value: '512M' } });
  fireEvent.click(screen.getByRole('button', { name: /Save 1 change/ }));
  await flush(); await flush();
  expect(ini.memory_limit).toBe('512M');
  expect((await openRaw()).value).toBe('memory_limit = 512M');
});

it('shows an applied preset in the raw editor', async () => {
  await mount();
  fireEvent.click(screen.getByRole('button', { name: /Laravel/ }));
  await flush(); await flush();
  expect((await openRaw()).value).toContain('memory_limit = 512M');
});

it('shows the keys stored before a save failed halfway', async () => {
  await mount();
  api.updatePHPConfigKey
    .mockImplementationOnce(async (_v: string, k: string, v: string) => { ini[k] = v; return { status: 'ok' }; })
    .mockRejectedValueOnce(new Error('disk full'));
  fireEvent.click(screen.getByRole('button', { name: /Laravel/ }));
  await flush(); await flush();
  expect(screen.getByText(/disk full/)).toBeInTheDocument();
  expect((await openRaw()).value).toBe('memory_limit = 512M');
});

// F73179: text typed while php.ini was being saved was marked as saved.
it('keeps text typed during a raw save marked as unsaved', async () => {
  let done!: (v: unknown) => void;
  api.savePHPConfigRaw.mockImplementation(() => new Promise(r => { done = r; }));
  await mount();
  const box = await openRaw();
  fireEvent.change(box, { target: { value: 'a' } });
  fireEvent.click(screen.getByRole('button', { name: /Save php.ini/ }));
  fireEvent.change(box, { target: { value: 'ab' } });
  await act(async () => { done({ status: 'ok' }); });
  await flush();
  expect(api.savePHPConfigRaw).toHaveBeenCalledWith('8.3.2', 'a');
  expect(box.value).toBe('ab');
  expect(screen.getByRole('button', { name: /Save php.ini/ })).toBeEnabled();
});

it('control: an unchanged raw save is clean', async () => {
  api.savePHPConfigRaw.mockResolvedValue({ status: 'ok' });
  await mount();
  const box = await openRaw();
  fireEvent.change(box, { target: { value: 'a' } });
  fireEvent.click(screen.getByRole('button', { name: /Save php.ini/ }));
  await flush();
  expect(screen.getByRole('button', { name: /Save php.ini/ })).toBeDisabled();
});
