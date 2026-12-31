import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Settings from './Settings';

const apiMocks = vi.hoisted(() => ({
  fetchConfigRaw: vi.fn(), triggerReload: vi.fn(), fetchConfigExport: vi.fn(), fetchHealth: vi.fn(), fetchSystem: vi.fn(),
  fetchSettings: vi.fn(), saveSettings: vi.fn(), fetch2FAStatus: vi.fn(),
  fetchAdminPinStatus: vi.fn(() => Promise.resolve({ configured: true, source: 'config' })), changeAdminPin: vi.fn(),
  setup2FA: vi.fn(), verify2FA: vi.fn(), disable2FA: vi.fn(), generateRecoveryCodes: vi.fn(), sendNotifyTest: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const press = async (name: RegExp) => { fireEvent.click(screen.getAllByRole('button', { name })[0]); await flush(); };

beforeEach(() => {
  vi.clearAllMocks();
  apiMocks.fetchSettings.mockResolvedValue({ 'global.http_listen': ':80', 'global.max_connections': '4321' });
  apiMocks.fetchConfigRaw.mockResolvedValue({ content: '' });
  apiMocks.fetchHealth.mockResolvedValue({});
  apiMocks.fetchSystem.mockResolvedValue({});
  apiMocks.fetch2FAStatus.mockResolvedValue({ enabled: false });
  apiMocks.triggerReload.mockResolvedValue({});
  apiMocks.saveSettings.mockResolvedValue({});
});

// F73350: "65,536" was sent as 0 and reported as saved, so the server never
// got to refuse it.
describe('F73350 Settings: a number field', () => {
  it.each([
    [/^Save Settings$/, '100', 100], [/^Save Settings$/, '', 0], [/^Save Settings$/, '65,536', '65,536'],
    [/Save & Reload/, '100', 100], [/Save & Reload/, '7 days', '7 days'],
  ])('%s sends %j as %j', async (button, typed, sent) => {
    render(<Settings />);
    await flush();
    fireEvent.change(screen.getByDisplayValue('4321'), { target: { value: typed } });
    await press(button);
    expect(apiMocks.saveSettings).toHaveBeenCalledWith({ 'global.max_connections': sent });
  });
});

// F73352: the notes of switches, lists and secrets were never on the page.
describe('F73352 Settings: field notes', () => {
  it.each([
    ['text (control)', /"auto" or a number/, null],
    ['toggle', /Enable HTTP\/3 via QUIC/, null],
    ['secret', /Message @BotFather/, /^Integrations$/],
  ])('%s', async (_, note, tab) => {
    render(<Settings />);
    await flush();
    if (tab) for (const b of screen.getAllByRole('button')) if (tab.test(b.textContent ?? '')) { fireEvent.click(b); await flush(); break; }
    expect(screen.queryByText(note)).not.toBeNull();
  });
});

// F73353: "Apply Defaults" put the admin panel on every address, and after a
// failed load it marked defaults over settings the page never saw.
describe('F73353 Settings: Apply Defaults', () => {
  it('control: fills an empty field and keeps a set one', async () => {
    render(<Settings />);
    await flush();
    await press(/Apply Defaults/);
    await press(/^Save Settings$/);
    const sent = apiMocks.saveSettings.mock.calls[0][0];
    expect(sent['global.https_listen']).toBe(':443');
    expect(sent).not.toHaveProperty('global.max_connections');
  });

  it('keeps the admin panel on loopback', async () => {
    render(<Settings />);
    await flush();
    await press(/Apply Defaults/);
    await press(/^Save Settings$/);
    expect(apiMocks.saveSettings.mock.calls[0][0]['global.admin.listen']).toBe('127.0.0.1:9443');
  });

  it('is off while the settings could not be loaded', async () => {
    apiMocks.fetchSettings.mockRejectedValue(new Error('gateway timeout'));
    render(<Settings />);
    await flush();
    await press(/Apply Defaults/);
    expect(screen.queryByText('Unsaved changes')).toBeNull();
  });
});
