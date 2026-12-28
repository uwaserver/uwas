import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Apps from './Apps';
import { ConfirmContext } from '@/components/useConfirm';

// F73357: a deploy key made for app A arrived after app B's dialog had been
// opened and put A's key path (and public key) into B's form.

const apiMocks = vi.hoisted(() => ({
  fetchApps: vi.fn(), fetchApp: vi.fn(), createApp: vi.fn(), updateApp: vi.fn(), deleteApp: vi.fn(),
  startApp: vi.fn(), stopApp: vi.fn(), restartApp: vi.fn(), fetchAppLogs: vi.fn(), deployApp: vi.fn(),
  deployAppLive: vi.fn(), fetchAppStats: vi.fn(), fetchAppDeployPreflight: vi.fn(),
  generateAppDeployKey: vi.fn(), fetchAppWebhookStatus: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn().mockResolvedValue(null) };
const flush = () => act(async () => {});
const app = (n: string) => ({ name: n, runtime: 'node', command: `node ${n}.js`, port: 3001, deploy: { git_url: `git@example.com:${n}.git`, ssh_key_path: '' } });

describe.each(['Deploy', 'Edit'])('a deploy key made from %s', button => {
  let finish: (v: unknown) => void;
  beforeEach(async () => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchApps.mockResolvedValue([app('a'), app('b')]);
    apiMocks.fetchApp.mockImplementation(async (n: string) => ({ app: app(n) }));
    apiMocks.fetchAppDeployPreflight.mockResolvedValue(null);
    apiMocks.fetchAppWebhookStatus.mockResolvedValue(null);
    apiMocks.generateAppDeployKey.mockImplementation(() => new Promise(r => { finish = r; }));
    render(<ConfirmContext.Provider value={confirmValue}><Apps /></ConfirmContext.Provider>);
    await flush();
    await open(0);
    fireEvent.click(screen.getAllByRole('button', { name: /^Generate/ })[0]); await flush();
    expect(apiMocks.generateAppDeployKey).toHaveBeenCalledWith('a');
  });
  const open = async (i: number) => {
    fireEvent.click(screen.getAllByRole('button', { name: button })[i]); await flush();
  };
  const arrive = async () => { finish({ private_key_path: '/keys/a/id', public_key: 'ssh-ed25519 KEY-A' }); await flush(); };

  it('control: fills the form it was made for', async () => {
    await arrive();
    expect(screen.queryByDisplayValue('/keys/a/id')).not.toBeNull();
    expect(screen.queryByText('ssh-ed25519 KEY-A')).not.toBeNull();
  });

  it('stays out of the next app\'s form', async () => {
    await open(1);
    expect(screen.queryByDisplayValue('git@example.com:b.git')).not.toBeNull();
    await arrive();
    expect(screen.queryByDisplayValue('/keys/a/id')).toBeNull();
    expect(screen.queryByText('ssh-ed25519 KEY-A')).toBeNull();
  });
});
