import { beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import PHPConfig from '@/pages/PHPConfig';
import { ConfirmContext } from '@/components/useConfirm';

// F73438: a cleared field was written as "max_input_vars =". PHP reads an empty
// quantity as 0 (zend_ini_parse_quantity), not as its default, so every form
// variable was dropped; opcache.enable went off the same way.

const api = vi.hoisted(() => ({
  fetchPHP: vi.fn(), fetchPHPConfig: vi.fn(), fetchPHPConfigRaw: vi.fn(),
  updatePHPConfigKey: vi.fn(), savePHPConfigRaw: vi.fn(), restartPHP: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
const flush = () => act(async () => {});

beforeEach(() => {
  Object.values(api).forEach(fn => fn.mockReset());
  api.fetchPHP.mockResolvedValue([{ version: '8.3.2', sapi: 'fpm', disabled: false }]);
  api.fetchPHPConfig.mockResolvedValue({ max_input_vars: '3001', 'date.timezone': 'Europe/Paris' });
  api.fetchPHPConfigRaw.mockResolvedValue({ content: '' });
  api.updatePHPConfigKey.mockResolvedValue({ status: 'ok' });
});

it.each([
  ['max_input_vars', '3001', '', false],
  ['max_input_vars', '3001', '4000', true], // control
  ['date.timezone', 'Europe/Paris', '', true], // control: empty is a real value here
])('%s: %s to "%s" is saved: %s', async (key, from, to, ok) => {
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><PHPConfig /></ConfirmContext.Provider>);
  await flush();
  fireEvent.change(screen.getByDisplayValue(from), { target: { value: to } });
  fireEvent.click(screen.getByRole('button', { name: /^Save/ }));
  await flush();
  if (ok) expect(api.updatePHPConfigKey).toHaveBeenCalledWith(expect.anything(), key, to);
  else expect(api.updatePHPConfigKey).not.toHaveBeenCalled();
});
