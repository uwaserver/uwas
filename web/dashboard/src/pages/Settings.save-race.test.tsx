import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Settings from './Settings';

// F73085: a finished save marked every field as saved, also one changed while
// it ran: the form showed the new value, "Unsaved changes" was gone and Save
// was off, so the change was lost. Save & Reload replaced it as well.
// F73086: a failed settings request was dropped, so the page showed every
// setting empty or off, without an error, and "Apply Defaults" could then
// write defaults over the real configuration.

const apiMocks = vi.hoisted(() => ({
  fetchConfigRaw: vi.fn(), triggerReload: vi.fn(), fetchConfigExport: vi.fn(), fetchHealth: vi.fn(), fetchSystem: vi.fn(),
  fetchSettings: vi.fn(), saveSettings: vi.fn(), fetch2FAStatus: vi.fn(),
  fetchAdminPinStatus: vi.fn(() => Promise.resolve({ configured: true, source: 'config' })), changeAdminPin: vi.fn(),
  setup2FA: vi.fn(), verify2FA: vi.fn(), disable2FA: vi.fn(), generateRecoveryCodes: vi.fn(), sendNotifyTest: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

beforeEach(() => {
  vi.clearAllMocks();
  apiMocks.fetchSettings.mockResolvedValue({ 'global.http_listen': ':80', 'global.https_listen': ':443' });
  apiMocks.fetchConfigRaw.mockResolvedValue({ content: '' });
  apiMocks.fetchHealth.mockResolvedValue({});
  apiMocks.fetchSystem.mockResolvedValue({});
  apiMocks.fetch2FAStatus.mockResolvedValue({ enabled: false });
  apiMocks.triggerReload.mockResolvedValue({});
});

describe('F73085 Settings: a change made while a save is running', () => {
  let finish: () => void;
  beforeEach(async () => {
    apiMocks.saveSettings.mockImplementation(() => new Promise(resolve => { finish = () => resolve({}); }));
    render(<Settings />);
    await flush();
    edit(':80', ':81');
  });

  const edit = (from: string, to: string) => fireEvent.change(screen.getByDisplayValue(from), { target: { value: to } });
  const press = async (name: RegExp) => { fireEvent.click(screen.getAllByRole('button', { name })[0]); await flush(); };
  const done = async () => { finish(); await flush(); };
  const unsaved = () => !!screen.queryByText('Unsaved changes');

  it('control: nothing is left to save when nothing changed meanwhile', async () => {
    await press(/^Save Settings$/);
    await done();
    expect(unsaved()).toBe(false);
  });

  it.each([['another field', ':443', ':8443', 'global.https_listen'], ['the same field', ':81', ':82', 'global.http_listen']])('%s stays unsaved', async (_, from, to, key) => {
    await press(/^Save Settings$/);
    edit(from, to);
    await done();
    expect(unsaved()).toBe(true);
    await press(/^Save Settings$/);
    expect(apiMocks.saveSettings).toHaveBeenLastCalledWith({ [key]: to });
  });

  it('survives Save & Reload', async () => {
    await press(/Save & Reload/);
    edit(':443', ':8443');
    apiMocks.fetchSettings.mockResolvedValue({ 'global.http_listen': ':81', 'global.https_listen': ':443' });
    await done();
    expect(screen.queryByDisplayValue(':8443')).not.toBeNull();
    expect(screen.queryByDisplayValue(':81')).not.toBeNull();
    expect(unsaved()).toBe(true);
  });
});

describe('F73086 Settings: the settings request fails', () => {
  it('control: a loaded page shows no error', async () => {
    render(<Settings />);
    await flush();
    expect(screen.queryByText(/Could not load settings/)).toBeNull();
    expect(screen.queryByDisplayValue(':80')).not.toBeNull();
  });

  it('says so instead of showing empty settings', async () => {
    apiMocks.fetchSettings.mockRejectedValue(new Error('gateway timeout'));
    render(<Settings />);
    await flush();
    expect(screen.queryByText('Could not load settings: gateway timeout')).not.toBeNull();
  });

  it('a failed reload keeps the values on the page', async () => {
    render(<Settings />);
    await flush();
    apiMocks.fetchSettings.mockRejectedValue(new Error('gateway timeout'));
    fireEvent.click(screen.getByRole('button', { name: /^Reload$/ }));
    await flush();
    expect(screen.queryByDisplayValue(':80')).not.toBeNull();
    expect(screen.queryByText('Could not load settings: gateway timeout')).not.toBeNull();
  });
});
