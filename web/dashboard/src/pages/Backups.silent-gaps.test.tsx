import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Backups from './Backups';

// F73312, F73313, F73314: what a backup lacks, what a restore left out and a
// destination that could not be listed were not shown.

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
const settle = () => act(async () => { for (let i = 0; i < 5; i++) await new Promise(r => setTimeout(r, 0)); });
const archive = { name: 'uwas-backup-1.tar.gz', size: 2048, created: '2026-11-26T03:00:00Z', provider: 'local' };

let list: unknown, created: unknown, restored: unknown;

describe('Backups that are not complete', () => {
  beforeEach(() => {
    list = { items: [archive], total: 1 };
    created = archive;
    restored = { status: 'restored' };
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      if (url.includes('/backups/schedule')) return json({ enabled: false, interval: '24h', keep: 7, last_backup: '', next_backup: '' });
      if (url.includes('/backups/restore')) return json(restored);
      if (url.includes('/backups')) return json(init?.method === 'POST' ? created : list);
      return json(url.includes('/domains') ? { items: [], total: 0 } : {});
    }));
  });
  afterEach(() => vi.unstubAllGlobals());

  const create = async () => { fireEvent.click(screen.getByText('Create Backup Now')); await settle(); };
  const restore = async () => {
    fireEvent.click(screen.getAllByRole('button', { name: /restore/i })[0]);
    await settle();
    fireEvent.click(screen.getAllByRole('button', { name: /restore/i }).at(-1)!);
    await settle();
  };

  it('control: complete ones', async () => {
    render(<Backups />);
    await settle();
    await create();
    expect(screen.getByText(/^Backup created: uwas-backup-1/).textContent).not.toMatch(/incomplete/i);
    await restore();
    expect(screen.getByText(/^Backup restored: uwas-backup-1/).textContent).not.toMatch(/not restored/i);
  });
  it('names what a new backup lacks', async () => {
    created = { ...archive, warnings: ['the MySQL/MariaDB databases are missing: Access denied'] };
    render(<Backups />);
    await settle();
    await create();
    expect(screen.getByText(/databases are missing: Access denied/)).toBeTruthy();
  });
  it('names what a restore left out', async () => {
    restored = { status: 'restored', skipped: ['databases/docker-shop.sql (import it into the container by hand)'] };
    render(<Backups />);
    await settle();
    await restore();
    expect(screen.getByText(/databases\/docker-shop\.sql/)).toBeTruthy();
  });
  it('says that the restored configuration was not loaded', async () => { // F73558
    restored = { status: 'restored', reload_error: 'duplicate host shop.test' };
    render(<Backups />);
    await settle();
    await restore();
    expect(screen.getByText(/duplicate host shop\.test/)).toBeTruthy();
  });
  it('an unreachable destination is not an empty one', async () => {
    list = { items: [], total: 0, errors: { s3: 'InvalidAccessKeyId' } };
    render(<Backups />);
    await settle();
    expect(screen.getByText(/InvalidAccessKeyId/)).toBeTruthy();
    expect(screen.queryByText(/No backups yet/)).toBeNull();
  });
});
