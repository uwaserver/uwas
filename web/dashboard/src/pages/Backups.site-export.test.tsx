import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Backups from './Backups';

// #125: a site's files and database can be backed up from the panel and the
// archive downloaded, instead of tar + mysqldump + scp over SSH.

const api = vi.hoisted(() => ({
  fetchBackups: vi.fn(), createBackup: vi.fn(), restoreBackup: vi.fn(), deleteBackup: vi.fn(),
  fetchBackupSchedule: vi.fn(), updateBackupSchedule: vi.fn(), fetchFeatures: vi.fn(),
  fetchDomains: vi.fn(), backupDomain: vi.fn(), restoreSiteBackup: vi.fn(), downloadBackup: vi.fn(),
}));
vi.mock('@/lib/api', () => api);

const settle = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

const SITE = { name: 'uwas-domain-blog.example.com-20261211-010203.000000000.tar.gz', size: 2048, created: '2026-12-11T01:02:03Z', provider: 'local' };
const FULL = { name: 'uwas-backup-20261210-000000.000000000.tar.gz', size: 1024, created: '2026-12-10T00:00:00Z', provider: 'local' };

describe('Backups site export (#125)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.fetchFeatures.mockResolvedValue({});
    api.fetchBackupSchedule.mockResolvedValue({ enabled: false, interval: '24h', keep: 7, last_backup: '', next_backup: '' });
    api.fetchBackups.mockResolvedValue([FULL]);
    api.fetchDomains.mockResolvedValue([
      { host: 'proxy.example.com', type: 'proxy', root: '', aliases: null, ssl: 'off' },
      { host: 'blog.example.com', type: 'php', root: '/var/www/blog', aliases: null, ssl: 'auto' },
    ]);
    api.backupDomain.mockResolvedValue(SITE);
  });
  afterEach(() => vi.unstubAllGlobals());

  it('offers only domains with a web root and backs up the chosen one', async () => {
    render(<Backups />);
    await settle();
    const picker = screen.getByLabelText('Site to back up') as HTMLSelectElement;
    expect([...picker.options].map(o => o.value)).toEqual(['blog.example.com']);

    api.fetchBackups.mockResolvedValue([SITE, FULL]);
    fireEvent.click(screen.getByRole('button', { name: /Back Up Site/ }));
    await settle();
    expect(api.backupDomain).toHaveBeenCalledWith('blog.example.com', 'local');
    expect(screen.getByText(/Site backup created/)).toBeTruthy();
  });

  it('names what a site backup does not hold (F73522)', async () => {
    api.backupDomain.mockResolvedValue({ ...SITE, warnings: ['no configuration was found for blog.example.com'] });
    render(<Backups />);
    await settle();
    fireEvent.click(screen.getByRole('button', { name: /Back Up Site/ }));
    await settle();
    expect(screen.getByText(/Not complete: no configuration was found for blog\.example\.com\./)).toBeTruthy();
  });

  it('downloads an archive under its own name', async () => {
    const blob = new Blob(['x']);
    api.downloadBackup.mockResolvedValue(blob);
    const createObjectURL = vi.fn(() => 'blob:1');
    vi.stubGlobal('URL', Object.assign(Object.create(URL), { createObjectURL, revokeObjectURL: vi.fn() }));
    const clicked: string[] = [];
    const orig = HTMLAnchorElement.prototype.click;
    HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) { clicked.push(this.download); };
    try {
      render(<Backups />);
      await settle();
      fireEvent.click(screen.getByRole('button', { name: /Download/ }));
      await settle();
    } finally {
      HTMLAnchorElement.prototype.click = orig;
    }
    expect(api.downloadBackup).toHaveBeenCalledWith(FULL.name, 'local');
    expect(createObjectURL).toHaveBeenCalledWith(blob);
    expect(clicked).toEqual([FULL.name]);
  });

  const openRestore = async () => {
    render(<Backups />);
    await settle();
    fireEvent.click(screen.getByRole('button', { name: /Restore/ }));
    await settle();
  };

  it('restores a site backup, by default after saving the site as it is now', async () => {
    api.fetchBackups.mockResolvedValue([SITE]);
    api.restoreSiteBackup.mockResolvedValue({ status: 'restored', domain: 'blog.example.com', root: '/var/www/blog', database: 'wp_blog', kept_wp_config: true, saved_as: 'now.tar.gz' });
    await openRestore();
    expect(screen.getByRole('dialog', { name: 'Restore Site' }).textContent).toMatch(/database of blog\.example\.com/);
    fireEvent.click(screen.getByRole('button', { name: 'Restore Now' }));
    await settle();
    expect(api.restoreSiteBackup).toHaveBeenCalledWith(SITE.name, 'local', true);
    expect(api.restoreBackup).not.toHaveBeenCalled();
    expect(screen.getByText(/files and the database wp_blog\. The current wp-config\.php was kept\. The site as it was before is in now\.tar\.gz/)).toBeTruthy();
  });

  it('shows why a restore failed, and can restore without saving first', async () => {
    api.fetchBackups.mockResolvedValue([SITE]);
    api.restoreSiteBackup.mockRejectedValue(new Error('so nothing was restored: disk full'));
    await openRestore();
    fireEvent.click(screen.getByRole('checkbox', { name: 'Back up the current site first' }));
    fireEvent.click(screen.getByRole('button', { name: 'Restore Now' }));
    await settle();
    expect(api.restoreSiteBackup).toHaveBeenCalledWith(SITE.name, 'local', false);
    expect(screen.getByText(/nothing was restored: disk full/)).toBeTruthy();
  });

  it('asks for the domain first when it is not on this server', async () => {
    api.fetchBackups.mockResolvedValue([{ ...SITE, name: SITE.name.replace('blog', 'gone') }]);
    await openRestore();
    expect(screen.getByText(/Add it on the Domains page first/)).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Restore Now' })).toHaveProperty('disabled', true);
  });
});
