import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Settings from './Settings';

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

describe('Settings brand colour', () => {
  const fill = () => document.documentElement.style.getPropertyValue('--brand-fill-dark');

  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    document.documentElement.removeAttribute('style');
    apiMocks.fetchSettings.mockResolvedValue({ 'global.admin.branding.primary_color': '' });
    apiMocks.fetchConfigRaw.mockResolvedValue({ content: '' });
    apiMocks.fetchHealth.mockResolvedValue({});
    apiMocks.fetchSystem.mockResolvedValue({});
    apiMocks.fetch2FAStatus.mockResolvedValue({ enabled: false });
  });

  const saveColor = async () => {
    render(<Settings />);
    await flush();
    fireEvent.change(screen.getByLabelText('Primary Color'), { target: { value: '#16a34a' } });
    expect(fill()).toBe('');
    fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }));
    await flush();
  };

  it('colours the panel once it is saved', async () => {
    apiMocks.saveSettings.mockResolvedValue({});
    await saveColor();
    expect(fill()).toBe('#16a34a');
  });

  it('keeps the old colour when saving fails', async () => {
    apiMocks.saveSettings.mockRejectedValue(new Error('disk full'));
    await saveColor();
    expect(fill()).toBe('');
  });
});
