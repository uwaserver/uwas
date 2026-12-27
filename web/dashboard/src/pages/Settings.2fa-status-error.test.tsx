import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Settings from './Settings';

// F73096: a failed 2FA status request was turned into { enabled: false }, so the
// page stated "Disabled" and offered Enable 2FA for an account that has 2FA on,
// and the reason was shown nowhere.

const apiMocks = vi.hoisted(() => ({
  fetchConfigRaw: vi.fn(),
  triggerReload: vi.fn(),
  fetchConfigExport: vi.fn(),
  fetchHealth: vi.fn(),
  fetchSystem: vi.fn(),
  fetchSettings: vi.fn(),
  saveSettings: vi.fn(),
  fetch2FAStatus: vi.fn(),
  fetchAdminPinStatus: vi.fn(() => Promise.resolve({ configured: true, source: 'config' })),
  changeAdminPin: vi.fn(),
  setup2FA: vi.fn(),
  verify2FA: vi.fn(),
  disable2FA: vi.fn(),
  generateRecoveryCodes: vi.fn(),
  sendNotifyTest: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

const openAdmin = async () => {
  render(<Settings />);
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Security' }));
};

describe('Settings 2FA status', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchSettings.mockResolvedValue({ 'global.http_listen': ':80' });
    apiMocks.fetchConfigRaw.mockResolvedValue({ content: 'global:\n  http_listen: ":80"\n' });
    apiMocks.fetchHealth.mockResolvedValue({});
    apiMocks.fetchSystem.mockResolvedValue({});
    apiMocks.fetch2FAStatus.mockResolvedValue({ enabled: false });
    apiMocks.triggerReload.mockResolvedValue({});
    apiMocks.saveSettings.mockResolvedValue({});
  });

  it('control: an answered status is shown', async () => {
    await openAdmin();
    expect(screen.getByRole('button', { name: 'Enable 2FA' })).toBeTruthy();
    expect(screen.queryByText(/Could not check 2FA status/)).toBeNull();
  });

  it('a failed status request is an error, not "Disabled"', async () => {
    apiMocks.fetch2FAStatus.mockRejectedValueOnce(new Error('gateway timeout'));
    await openAdmin();
    expect(screen.queryByRole('button', { name: 'Enable 2FA' })).toBeNull();
    expect(screen.getByText(/Could not check 2FA status: gateway timeout/)).toBeTruthy();
    // One failed side request does not fail the settings load.
    expect(screen.queryByText(/Could not load settings/)).toBeNull();

    apiMocks.fetch2FAStatus.mockResolvedValue({ enabled: true });
    fireEvent.click(screen.getByRole('button', { name: 'Check again' }));
    await flush();
    expect(screen.queryByText(/Could not check 2FA status/)).toBeNull();
    expect(screen.getByRole('button', { name: 'Disable 2FA' })).toBeTruthy();
  });
});
