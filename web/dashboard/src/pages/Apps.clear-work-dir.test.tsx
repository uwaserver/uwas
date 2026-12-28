import { it, expect, vi } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Apps from './Apps';
import { ConfirmContext } from '@/components/useConfirm';

const APP = { name: 'api', runtime: 'node', port: 3001, command: 'node app.js', work_dir: '/srv/old', env: {} };
const apiMocks = vi.hoisted(() => Object.fromEntries([
  'fetchApps', 'fetchApp', 'createApp', 'updateApp', 'deleteApp', 'startApp', 'stopApp', 'restartApp',
  'fetchAppLogs', 'deployApp', 'deployAppLive', 'fetchAppStats', 'fetchAppDeployPreflight',
  'generateAppDeployKey', 'fetchAppWebhookStatus',
].map(n => [n, vi.fn()])));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

// F73380: an emptied work directory was left out of the request, so the old one
// stayed although the form showed the default directory.
it('sends an emptied work directory', async () => {
  apiMocks.fetchApps.mockResolvedValue([APP]);
  apiMocks.fetchApp.mockResolvedValue({ app: APP });
  apiMocks.updateApp.mockResolvedValue({ app: APP, started: true });
  apiMocks.fetchAppDeployPreflight.mockResolvedValue(null);
  apiMocks.fetchAppWebhookStatus.mockResolvedValue(null);
  const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn().mockResolvedValue(null) };
  render(<ConfirmContext.Provider value={confirmValue}><Apps /></ConfirmContext.Provider>);
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
  await flush();
  fireEvent.change(screen.getByDisplayValue('/srv/old'), { target: { value: '' } });
  fireEvent.click(screen.getByRole('button', { name: /save|update/i }));
  await flush();
  const [name, body] = apiMocks.updateApp.mock.calls[0];
  expect(name).toBe('api'); // control
  expect(body.command).toBe('node app.js'); // control
  expect(body.work_dir).toBe('');
});
