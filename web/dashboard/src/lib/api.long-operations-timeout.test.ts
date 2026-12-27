import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import * as api from './api';

// F73049: the admin server runs these requests to the end before it answers
// and allows five minutes (WriteTimeout). With the 30 s default the panel
// reported "Request timed out" for a restore, clone or update that was still
// running and later succeeded, which invites starting it a second time.

const longOperations: [string, () => Promise<unknown>][] = [
  ['restoreBackup', () => api.restoreBackup('b.tar.gz', 'local')],
  ['renewCert', () => api.renewCert('a.example')],
  ['cloneSite', () => api.cloneSite({ source_domain: 'a.example', target_domain: 'b.example' })],
  ['migrateSite', () => api.migrateSite({ source_host: 'h', source_path: '/p', domain: 'a.example' })],
  ['wpUpdateCore', () => api.wpUpdateCore('a.example')],
  ['wpUpdatePlugins', () => api.wpUpdatePlugins('a.example')],
  ['wpPluginAction', () => api.wpPluginAction('a.example', 'update', 'p')],
  ['wpFixPermissions', () => api.wpFixPermissions('a.example')],
  ['wpOptimizeDB', () => api.wpOptimizeDB('a.example')],
  ['performUpdate', () => api.performUpdate()],
  ['installCloudflared', () => api.installCloudflared()],
  ['createDockerDB', () => api.createDockerDB('mariadb', 'db', 3307, 'x')],
  ['uninstallDatabase', () => api.uninstallDatabase()],
  ['restartDB', () => api.restartDB()],
  ['restartService', () => api.restartService('nginx')],
  ['executeCron', () => api.executeCron('a.example', '* * * * *', 'true')],
  ['fetchDoctorFix', () => api.fetchDoctorFix()],
  ['installSoftware', () => api.installSoftware({ template_id: 'n8n', name: 'n' })],
  ['connectSoftwareDomain', () => api.connectSoftwareDomain('n', 'a.example')],
  ['disconnectSoftwareDomain', () => api.disconnectSoftwareDomain('n')],
  ['deleteSoftware', () => api.deleteSoftware('n')],
  ['startSoftware', () => api.startSoftware('n')],
  ['stopSoftware', () => api.stopSoftware('n')],
  ['restartSoftware', () => api.restartSoftware('n')],
  ['updateSoftware', () => api.updateSoftware('n')],
  ['updateAllSoftware', () => api.updateAllSoftware()],
  ['backupSoftware', () => api.backupSoftware('n')],
  ['backupAllSoftware', () => api.backupAllSoftware()],
  ['restoreSoftwareBackup', () => api.restoreSoftwareBackup('n', 'b')],
  ['createApp', () => api.createApp({ name: 'x' })],
  ['updateApp', () => api.updateApp('x', {})],
  ['startApp', () => api.startApp('x')],
  ['restartApp', () => api.restartApp('x')],
  ['deleteDomain', () => api.deleteDomain('a.example', true)],
];

// Answers after `seconds`, unless the client aborts first.
function serverAnswersAfter(seconds: number) {
  vi.stubGlobal('fetch', vi.fn((_url: string, init: RequestInit) => new Promise((resolve, reject) => {
    const id = setTimeout(() => resolve({ ok: true, status: 200, json: async () => ({ status: 'done' }) }), seconds * 1000);
    init.signal?.addEventListener('abort', () => {
      clearTimeout(id);
      reject(new DOMException('aborted', 'AbortError'));
    });
  })));
}

const outcome = (p: Promise<unknown>) => p.then(() => 'answered', (e: Error) => e.message);

describe('requests the server answers only when the work is done', () => {
  beforeEach(() => { vi.useFakeTimers(); });
  afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

  it('control: an answer within 30 s arrives', async () => {
    serverAnswersAfter(20);
    const result = outcome(api.restoreBackup('b.tar.gz', 'local'));
    await vi.advanceTimersByTimeAsync(21_000);
    expect(await result).toBe('answered');
  });

  it('control: an ordinary request still gives up after 30 s', async () => {
    serverAnswersAfter(120);
    const result = outcome(api.fetchStats());
    await vi.advanceTimersByTimeAsync(31_000);
    expect(await result).toBe('Request timed out after 30s');
  });

  it.each(longOperations)('%s waits for an answer that takes two minutes', async (_name, call) => {
    serverAnswersAfter(120);
    const result = outcome(call());
    await vi.advanceTimersByTimeAsync(121_000);
    expect(await result).toBe('answered');
  });

  it('gives up once the server would have', async () => {
    serverAnswersAfter(600);
    const result = outcome(api.restoreBackup('b.tar.gz', 'local'));
    await vi.advanceTimersByTimeAsync(301_000);
    expect(await result).toBe('Request timed out after 300s');
  });
});
