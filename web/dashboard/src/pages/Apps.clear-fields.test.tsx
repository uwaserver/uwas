import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Apps from './Apps';
import { ConfirmContext } from '@/components/useConfirm';

const apiMocks = vi.hoisted(() => ({
  fetchApps: vi.fn(),
  fetchApp: vi.fn(),
  createApp: vi.fn(),
  updateApp: vi.fn(),
  deleteApp: vi.fn(),
  startApp: vi.fn(),
  stopApp: vi.fn(),
  restartApp: vi.fn(),
  fetchAppLogs: vi.fn(),
  deployApp: vi.fn(),
  deployAppLive: vi.fn(),
  fetchAppStats: vi.fn(),
  fetchAppDeployPreflight: vi.fn(),
  generateAppDeployKey: vi.fn(),
  fetchAppWebhookStatus: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = {
  confirmAction: vi.fn().mockResolvedValue(true),
  promptText: vi.fn().mockResolvedValue(null),
};
const flush = () => act(async () => {});

const APP = {
  name: 'api', runtime: 'node', port: 3001, description: 'old text', command: 'node old.js', startup_timeout: 90,
  env: { KEY: 'value' },
  deploy: { git_url: 'https://example.com/r.git', git_branch: 'dev', build_cmd: 'npm run build', health_path: '/up', branch_filter: 'dev' },
};

// F73171: a field emptied in the form was left out of the request, so the old
// value stayed behind an "Updated" message.
describe('Apps clears emptied fields', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchApps.mockResolvedValue([APP]);
    apiMocks.fetchApp.mockResolvedValue({ app: APP });
    apiMocks.updateApp.mockResolvedValue({ app: APP, started: true });
    apiMocks.fetchAppDeployPreflight.mockResolvedValue(null);
    apiMocks.fetchAppWebhookStatus.mockResolvedValue(null);
  });

  const mount = async () => {
    render(<ConfirmContext.Provider value={confirmValue}><Apps /></ConfirmContext.Provider>);
    await flush();
  };

  it('sends emptied fields of the edit form', async () => {
    await mount();
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
    await flush();
    for (const v of ['old text', 'node old.js', '90', 'KEY=value', '/up']) {
      fireEvent.change(screen.getByDisplayValue(v), { target: { value: '' } });
    }
    fireEvent.click(screen.getByRole('button', { name: /save|update/i }));
    await flush();
    const [name, body] = apiMocks.updateApp.mock.calls[0];
    expect(name).toBe('api');
    expect(body.runtime).toBe('node'); // control
    expect(body.deploy.build_cmd).toBe('npm run build'); // control
    expect(body).toMatchObject({ description: '', command: '', startup_timeout: 0, env: {} });
    expect(body.deploy.health_path).toBe('');
    // Masked by the server, so blank here says nothing: never cleared.
    expect(body.deploy.ssh_key_path).toBeUndefined();
    expect(body.deploy.git_token).toBeUndefined();
  });

  it('sends an emptied branch filter, but nothing empty when the settings did not load', async () => {
    await mount();
    fireEvent.click(screen.getByRole('button', { name: /^deploy/i }));
    await flush();
    const filter = screen.getAllByDisplayValue('dev').at(-1)!;
    fireEvent.change(filter, { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: /save webhook/i }));
    await flush();
    expect(apiMocks.updateApp.mock.calls[0][1].deploy).toMatchObject({ git_branch: 'dev', branch_filter: '' });
    expect(apiMocks.updateApp.mock.calls[0][1].deploy.webhook_secret).toBeUndefined();
  });

  it('does not clear stored settings from a form that failed to load', async () => {
    apiMocks.fetchApp.mockRejectedValue(new Error('down'));
    await mount();
    fireEvent.click(screen.getByRole('button', { name: /^deploy/i }));
    await flush();
    fireEvent.click(screen.getByRole('button', { name: /save webhook/i }));
    await flush();
    const deploy = apiMocks.updateApp.mock.calls[0]?.[1].deploy ?? {};
    expect(Object.values(deploy).filter(v => v !== undefined)).toEqual([]);
  });
});
