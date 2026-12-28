import { beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import PHPConfig from '@/pages/PHPConfig';
import { ConfirmContext } from '@/components/useConfirm';

// F73360: values PHP documents were called invalid: memory_limit = -1 (no
// limit), sizes in plain bytes, and post_max_size = 0 (no limit), which was
// also compared as smaller than any upload size.

const api = vi.hoisted(() => ({
  fetchPHP: vi.fn(), fetchPHPConfig: vi.fn(), fetchPHPConfigRaw: vi.fn(),
  updatePHPConfigKey: vi.fn(), savePHPConfigRaw: vi.fn(), restartPHP: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
const flush = () => act(async () => {});

beforeEach(() => {
  Object.values(api).forEach(fn => fn.mockReset());
  api.fetchPHP.mockResolvedValue([{ version: '8.3.2', sapi: 'fpm', disabled: false }]);
  api.fetchPHPConfig.mockResolvedValue({ memory_limit: '129M', upload_max_filesize: '65M', post_max_size: '66M' });
  api.fetchPHPConfigRaw.mockResolvedValue({ content: '' });
  api.updatePHPConfigKey.mockResolvedValue({ status: 'ok' });
});

it.each([
  ['memory_limit', '129M', '256M', true], ['memory_limit', '129M', 'lots', false], ['memory_limit', '129M', '-5M', false],
  ['post_max_size', '66M', '10M', false],
  ['memory_limit', '129M', '-1', true], ['memory_limit', '129M', '268435456', true], ['post_max_size', '66M', '0', true],
])('%s: %s to %s is accepted: %s', async (key, from, to, ok) => {
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><PHPConfig /></ConfirmContext.Provider>);
  await flush();
  fireEvent.change(screen.getByDisplayValue(from), { target: { value: to } });
  fireEvent.click(screen.getByRole('button', { name: /^Save/ }));
  await flush();
  if (ok) expect(api.updatePHPConfigKey).toHaveBeenCalledWith(expect.anything(), key, to);
  else expect(api.updatePHPConfigKey).not.toHaveBeenCalled();
});
