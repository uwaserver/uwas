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

// F73207: the Deploy form says "Empty build command uses auto-detect", and the
// Edit form "Updated", but an emptied field kept its stored value.
describe('Apps emptied git fields', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchApps.mockResolvedValue([APP]);
    apiMocks.fetchApp.mockResolvedValue({ app: APP });
    apiMocks.updateApp.mockResolvedValue({ app: APP, started: true });
    apiMocks.deployAppLive.mockResolvedValue({ ok: true });
    apiMocks.fetchAppDeployPreflight.mockResolvedValue(null);
    apiMocks.fetchAppWebhookStatus.mockResolvedValue(null);
  });
  const mount = async () => {
    render(<ConfirmContext.Provider value={confirmValue}><Apps /></ConfirmContext.Provider>);
    await flush();
  };
  const empty = (v: string) => fireEvent.change(screen.getAllByDisplayValue(v)[0], { target: { value: '' } });
  const openDeploy = async () => {
    fireEvent.click(screen.getByRole('button', { name: /^deploy/i }));
    await flush();
  };
  const submitDeploy = async () => {
    fireEvent.click(screen.getAllByRole('button', { name: /^deploy/i }).at(-1)!);
    await flush();
    return apiMocks.deployAppLive.mock.calls[0][1];
  };

  it('Edit removes the git source', async () => {
    await mount();
    fireEvent.click(screen.getByRole('button', { name: 'Edit' })); await flush();
    empty('https://example.com/r.git'); empty('npm run build');
    fireEvent.click(screen.getByRole('button', { name: /save|update/i })); await flush();
    const body = apiMocks.updateApp.mock.calls[0][1];
    expect(body.description).toBe('old text'); // control
    expect(body.deploy).toMatchObject({ git_url: '', git_branch: 'dev', build_cmd: '', health_path: '/up' });
  });

  it('Edit of an app without a git source sends no deploy settings', async () => {
    apiMocks.fetchApp.mockResolvedValue({ app: { ...APP, deploy: undefined } });
    await mount();
    fireEvent.click(screen.getByRole('button', { name: 'Edit' })); await flush();
    fireEvent.click(screen.getByRole('button', { name: /save|update/i })); await flush();
    expect(apiMocks.updateApp.mock.calls[0][1].deploy).toBeUndefined();
  });

  it('Deploy sends emptied optional fields', async () => {
    await mount(); await openDeploy();
    empty('npm run build'); empty('/up');
    const body = await submitDeploy();
    expect(body.git_url).toBe('https://example.com/r.git'); // control
    expect(body).toMatchObject({ git_branch: 'dev', build_cmd: '', health_path: '' });
  });

  it('Deploy leaves blanks out when the stored settings did not load', async () => {
    apiMocks.fetchApp.mockRejectedValue(new Error('down'));
    await mount(); await openDeploy();
    fireEvent.change(screen.getByPlaceholderText('https://github.com/user/repo.git'), { target: { value: 'https://example.com/x.git' } });
    const body = await submitDeploy();
    expect(body.git_url).toBe('https://example.com/x.git');
    expect(body.build_cmd).toBeUndefined();
    expect(body.health_path).toBeUndefined();
  });
});
