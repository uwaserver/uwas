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
const mount = async () => {
  render(<ConfirmContext.Provider value={confirmValue}><Apps /></ConfirmContext.Provider>);
  await flush();
};

const PEM = '-----BEGIN KEY-----\nabc=\ndef\n-----END KEY-----\n';
const APP = {
  name: 'api', runtime: 'docker', port: 3001, env: { A: '1', PRIVATE_KEY: PEM, PAD: ' x ', Z: '9' },
  docker: { container_port: 80, build: { context: '.', dockerfile: 'Old.Dockerfile' } },
};

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchApps.mockResolvedValue([APP, { ...APP, name: 'web' }]);
  apiMocks.fetchApp.mockResolvedValue({ app: APP });
  apiMocks.updateApp.mockResolvedValue({ app: APP, started: true });
  apiMocks.fetchAppWebhookStatus.mockResolvedValue(null);
});

const openEdit = async () => {
  await mount();
  fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]);
  await flush();
};
const save = async () => {
  fireEvent.click(screen.getByRole('button', { name: /^save/i }));
  await flush();
  return apiMocks.updateApp.mock.calls[0][1];
};

// F73274: the environment box holds one variable per line, so saving any edit
// cut a multi-line value (a private key) down to its first line.
describe('Apps edit keeps environment values', () => {
  it('leaves multi-line and padded values alone when another field is edited', async () => {
    await openEdit();
    fireEvent.change(screen.getByPlaceholderText('Internal API'), { target: { value: 'new text' } });
    const body = await save();
    expect(body.description).toBe('new text'); // control
    expect(body.env).toEqual(APP.env);
    expect(Object.keys(body.env)).toEqual(['A', 'PRIVATE_KEY', 'PAD', 'Z']);
  });

  it('keeps them when another variable is edited, and lets them be removed or replaced', async () => {
    await openEdit();
    const box = screen.getByPlaceholderText(/NODE_ENV=production/) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: box.value.replace('Z=9', 'Z=10').replace('PAD= x ', 'PAD=y') } });
    let body = await save();
    expect(body.env).toEqual({ A: '1', PRIVATE_KEY: PEM, PAD: 'y', Z: '10' });
    apiMocks.updateApp.mockClear();
    fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]);
    await flush();
    fireEvent.change(screen.getByPlaceholderText(/NODE_ENV=production/), { target: { value: 'A=1\nPRIVATE_KEY=short' } });
    body = await save();
    expect(body.env).toEqual({ A: '1', PRIVATE_KEY: 'short' });
  });
});

// F73280 / F73281
describe('Apps edit clears Dockerfile and Port', () => {
  it('sends both when emptied', async () => {
    await openEdit();
    fireEvent.change(screen.getByDisplayValue('Old.Dockerfile'), { target: { value: '' } });
    fireEvent.change(screen.getByDisplayValue('3001'), { target: { value: '' } });
    const body = await save();
    expect(body.docker.container_port).toBe(80); // control
    expect(body.docker.build).toEqual({ context: '.', dockerfile: '' });
    expect(body.port).toBe(0);
  });
});

// F73276: a slow answer for the app opened first replaced the log of the one
// opened after it, under the second app's name.
describe('Apps logs', () => {
  it('ignores the late log of an app that is no longer open', async () => {
    let late!: (v: unknown) => void;
    apiMocks.fetchAppLogs.mockImplementation((n: string) => n === 'api'
      ? new Promise(r => { late = r; }) : Promise.resolve({ log: 'LOG OF WEB', kind: 'runtime' }));
    await mount();
    fireEvent.click(screen.getAllByRole('button', { name: 'Logs' })[0]);
    fireEvent.click(screen.getAllByRole('button', { name: 'Logs' })[1]);
    await flush();
    expect(screen.getByText('web logs')).toBeInTheDocument();
    expect(screen.getByText('LOG OF WEB')).toBeInTheDocument(); // control
    await act(async () => { late({ log: 'LOG OF API', kind: 'build' }); });
    expect(screen.queryByText('LOG OF API')).toBeNull();
    expect(screen.getByText('LOG OF WEB')).toBeInTheDocument();
  });
});

// F73273: the app exists once it was created, so a refused deploy left the form
// open on a Create that could only answer "app already exists".
describe('Apps create from Git', () => {
  it('closes the form and names the app when the deploy request is refused', async () => {
    apiMocks.createApp.mockResolvedValue({ app: { name: 'shop' }, started: false });
    apiMocks.deployApp.mockRejectedValue(new Error('git not installed'));
    await mount();
    fireEvent.click(screen.getByRole('button', { name: /new app/i }));
    fireEvent.click(screen.getByRole('button', { name: /git source/i }));
    fireEvent.change(screen.getByPlaceholderText('my-api'), { target: { value: 'shop' } });
    fireEvent.change(screen.getByPlaceholderText('https://github.com/user/repo.git'), { target: { value: 'https://example.com/r.git' } });
    fireEvent.click(screen.getByRole('button', { name: /create & deploy/i }));
    await flush();
    expect(apiMocks.createApp).toHaveBeenCalledTimes(1); // control
    expect(screen.queryByRole('button', { name: /create & deploy/i })).toBeNull();
    expect(screen.getByText(/git not installed/)).toBeInTheDocument();
    expect(screen.getByText(/Created "shop" but Git deploy failed/)).toBeInTheDocument();
    expect(apiMocks.fetchApps).toHaveBeenCalledTimes(2);
  });
});
