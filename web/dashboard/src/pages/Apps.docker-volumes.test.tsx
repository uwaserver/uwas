import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Apps from './Apps';
import { ConfirmContext } from '@/components/useConfirm';

// ── Mocks ───────────────────────────────────────────────────────────────────
// One vi.fn per value imported by Apps.tsx; mount-time fetchers get
// resolved defaults in beforeEach, the rest stay inert unless invoked.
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
}));

vi.mock('@/lib/api', () => apiMocks);

const confirmValue = {
  confirmAction: vi.fn().mockResolvedValue(true),
  promptText: vi.fn().mockResolvedValue(null),
};

function renderPage() {
  return render(
    <ConfirmContext.Provider value={confirmValue}>
      <Apps />
    </ConfirmContext.Provider>,
  );
}

// Flush mount effects + in-flight promise chains without advancing the clock.
const flush = () => act(async () => {});

const APP = {
  name: 'kuma',
  runtime: 'docker',
  port: 3001,
  docker: { image: 'louislam/uptime-kuma:1', container_port: 3001, volumes: ['kuma-data:/app/data', 'kuma-cfg:/cfg:ro'] },
};

// #137: Docker apps had no way to set volumes from the dashboard, and the
// container runs with --rm, so data written by the app was lost on restart.
describe('Apps Docker volumes', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => {
      if (vi.isMockFunction(fn)) fn.mockReset();
    });
    apiMocks.fetchApps.mockResolvedValue([APP]);
    apiMocks.fetchApp.mockResolvedValue({ app: APP });
    apiMocks.updateApp.mockResolvedValue({ app: APP, started: false });
  });

  async function openEdit() {
    renderPage();
    await flush();
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
    await flush();
    return screen.getByLabelText(/Volumes/) as HTMLTextAreaElement;
  }

  it('prefills the stored volumes and keeps them on save', async () => {
    const field = await openEdit();
    expect(field.value).toBe('kuma-data:/app/data\nkuma-cfg:/cfg:ro');

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await flush();
    const body = apiMocks.updateApp.mock.calls[0][1] as { docker: { volumes: string[] } };
    expect(body.docker.volumes).toEqual(['kuma-data:/app/data', 'kuma-cfg:/cfg:ro']);
  });

  it('sends edited volumes, dropping blank lines', async () => {
    const field = await openEdit();
    fireEvent.change(field, { target: { value: ' kuma-data:/app/data \n\nlogs:/var/log/app\n' } });

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await flush();
    const body = apiMocks.updateApp.mock.calls[0][1] as { docker: { volumes: string[] } };
    expect(body.docker.volumes).toEqual(['kuma-data:/app/data', 'logs:/var/log/app']);
  });

  it('sends an empty list when every volume is removed', async () => {
    const field = await openEdit();
    fireEvent.change(field, { target: { value: '' } });

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await flush();
    const body = apiMocks.updateApp.mock.calls[0][1] as { docker: { volumes: string[] } };
    expect(body.docker.volumes).toEqual([]);
  });
});
