import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act, fireEvent } from '@testing-library/react';
import Migration from './Migration';

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), migrateSite: vi.fn(), migrateCPanel: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

async function uploadBackup() {
  fireEvent.click(screen.getByText(/cPanel Import/));
  const input = document.querySelector('input[type="file"]') as HTMLInputElement;
  fireEvent.change(input, { target: { files: [new File(['x'], 'cpmove-u.tar.gz')] } });
  fireEvent.click(screen.getByText('Import Backup'));
  await flush();
}

const hostInput = () => screen.queryByDisplayValue('old.example.net');

async function startMigration() {
  fireEvent.change(screen.getByPlaceholderText('root@192.168.1.100'), { target: { value: 'old.example.net' } });
  fireEvent.change(screen.getByPlaceholderText('/var/www/example.com/public_html'), { target: { value: '/var/www/html' } });
  fireEvent.change(screen.getAllByRole('combobox')[0], { target: { value: 'site.test' } });
  fireEvent.click(screen.getByRole('button', { name: /start migration/i }));
  await flush();
}

beforeEach(() => {
  vi.clearAllMocks();
  apiMocks.fetchDomains.mockResolvedValue([{ host: 'site.test' }]);
});

// F73140: the only error box was inside the SSH tab, so a refused backup
// left the cPanel tab exactly as it was before the upload.
describe('cPanel import failure', () => {
  it('shows the reason on the cPanel tab', async () => {
    apiMocks.migrateCPanel.mockRejectedValue(new Error('not a cPanel backup'));
    render(<Migration />); await flush();
    await uploadBackup();
    expect(apiMocks.migrateCPanel).toHaveBeenCalledTimes(1);
    console.log('CONTROL OK: the import request was sent and refused');
    console.log('EXPECTED: the reason is shown on the cPanel tab');
    console.log('ACTUAL: shown=' + !!screen.queryByText(/not a cPanel backup/));
    expect(screen.getAllByText(/not a cPanel backup/)).toHaveLength(1);
  });

  it('clears the reason when a retry succeeds', async () => {
    apiMocks.migrateCPanel.mockRejectedValueOnce(new Error('not a cPanel backup'))
      .mockResolvedValueOnce({ status: 'imported', domains: [], databases: [], ssl_certs: 0, files_count: 0, domains_added: [], errors: [] });
    render(<Migration />); await flush();
    await uploadBackup();
    fireEvent.click(screen.getByText('Import Backup')); await flush();
    expect(screen.getByText('Import Complete')).toBeTruthy();
    expect(screen.queryByText(/not a cPanel backup/)).toBeNull();
  });
});

// F73141: a rejected request set the step to "done" without a result, and
// nothing is rendered for that: no form and no "New Migration" button.
describe('SSH migration request failure', () => {
  it('returns to the filled-in form with the reason', async () => {
    apiMocks.migrateSite.mockRejectedValue(new Error('domain not found'));
    render(<Migration />); await flush();
    await startMigration();
    expect(apiMocks.migrateSite).toHaveBeenCalledTimes(1);
    expect(screen.getAllByText(/domain not found/)).toHaveLength(1);
    console.log('CONTROL OK: the request was refused and its reason is shown');
    console.log('EXPECTED: the form is back with the entered values');
    console.log('ACTUAL: form=' + !!hostInput() + ' newMigration=' + !!screen.queryByText(/New Migration/));
    expect(hostInput()).toBeTruthy();
    apiMocks.migrateSite.mockResolvedValue({ status: 'done' });
    fireEvent.click(screen.getByRole('button', { name: /start migration/i })); await flush();
    expect(apiMocks.migrateSite).toHaveBeenCalledTimes(2);
    expect(screen.queryByText(/domain not found/)).toBeNull();
  });

  it('control: a migration that ran and failed still shows its result', async () => {
    apiMocks.migrateSite.mockResolvedValue({ status: 'error', error: 'rsync exited 23' });
    render(<Migration />); await flush();
    await startMigration();
    expect(screen.getAllByText(/rsync exited 23/).length).toBeGreaterThan(0);
    expect(hostInput()).toBeNull();
  });
});
