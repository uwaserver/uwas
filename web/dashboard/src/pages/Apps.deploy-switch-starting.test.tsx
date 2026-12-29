import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Apps from './Apps';
import { ConfirmContext } from '@/components/useConfirm';

const apiMocks = vi.hoisted(() => ({
  fetchApps: vi.fn(), fetchApp: vi.fn(), createApp: vi.fn(), updateApp: vi.fn(), deleteApp: vi.fn(),
  startApp: vi.fn(), stopApp: vi.fn(), restartApp: vi.fn(), fetchAppLogs: vi.fn(), deployApp: vi.fn(),
  deployAppLive: vi.fn(), fetchAppStats: vi.fn(), fetchAppDeployPreflight: vi.fn(),
  generateAppDeployKey: vi.fn(), fetchAppWebhookStatus: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn().mockResolvedValue(null) };
const flush = () => act(async () => {});
const app = (n: string) => ({ name: n, runtime: 'node', command: `node ${n}.js`, port: 3001, running: true, deploy: { git_url: `git@example.com:${n}.git` } });
const show = async () => {
  render(<ConfirmContext.Provider value={confirmValue}><Apps /></ConfirmContext.Provider>);
  await flush();
};

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchApps.mockResolvedValue([app('a'), app('b')]);
  apiMocks.fetchApp.mockImplementation(async (n: string) => ({ app: app(n) }));
  apiMocks.fetchAppDeployPreflight.mockResolvedValue(null);
  apiMocks.fetchAppWebhookStatus.mockResolvedValue(null);
});

// F73614: a deploy whose dialog was closed wrote its log and its failure into the
// next app's dialog, blocked that app's own deploy, and closed it on success.
describe('a deploy still running when another app is opened', () => {
  let finish: (v: unknown) => void;
  let log: (s: string) => void;
  const openDeploy = async (i: number) => {
    fireEvent.click(screen.getAllByRole('button', { name: 'Deploy' })[i]); await flush();
  };
  beforeEach(async () => {
    apiMocks.deployAppLive.mockImplementation((_n, _b, onLog) => new Promise(r => { log = onLog; finish = r; }));
    await show();
    await openDeploy(0);
    fireEvent.click(screen.getByRole('button', { name: /Deploy now/ })); await flush();
    expect(apiMocks.deployAppLive.mock.calls[0][0]).toBe('a');
  });

  it('control: shows its log and result in its own dialog', async () => {
    act(() => log('step of a\n'));
    expect(screen.queryByText(/step of a/)).not.toBeNull();
    expect(screen.queryByRole('button', { name: /Deploying/ })).not.toBeNull();
    finish({ ok: true, log: '' }); await flush();
    expect(screen.queryByDisplayValue('git@example.com:a.git')).toBeNull();
  });

  it('keeps its log and failure out of the other dialog', async () => {
    await openDeploy(1);
    expect(screen.queryByRole('button', { name: /Deploy now/ })).not.toBeNull();
    act(() => log('step of a\n'));
    expect(screen.queryByText(/step of a/)).toBeNull();
    finish({ ok: false, log: 'whole log of a', error: 'build failed' }); await flush();
    expect(screen.queryByText(/whole log of a/)).toBeNull();
    expect(screen.queryByText('Deploy of a failed: build failed')).not.toBeNull();
  });

  it('does not close the other dialog when it succeeds', async () => {
    await openDeploy(1);
    finish({ ok: true, log: '' }); await flush();
    expect(screen.queryByDisplayValue('git@example.com:b.git')).not.toBeNull();
  });
});

// F73615: an app whose image was still being pulled read "stopped" and offered
// Start, although the server reports that it is starting.
it('shows an app that is being started as starting and offers Stop', async () => {
  apiMocks.fetchApps.mockResolvedValue([{ ...app('a'), running: false, starting: true }]);
  await show();
  expect(screen.queryByText('starting')).not.toBeNull();
  expect(screen.queryByText('stopped')).toBeNull();
  expect(screen.queryByRole('button', { name: 'Stop' })).not.toBeNull();
  expect(screen.queryByRole('button', { name: 'Start' })).toBeNull();
});
