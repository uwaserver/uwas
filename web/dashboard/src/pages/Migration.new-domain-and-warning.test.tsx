import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act, fireEvent } from '@testing-library/react';
import Migration from './Migration';

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), migrateSite: vi.fn(), migrateCPanel: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

async function migrate(select: string, typed?: string) {
  render(<Migration />); await flush();
  fireEvent.change(screen.getByPlaceholderText('root@192.168.1.100'), { target: { value: 'old.example.net' } });
  fireEvent.change(screen.getByPlaceholderText('/var/www/example.com/public_html'), { target: { value: '/var/www/html' } });
  fireEvent.change(screen.getAllByRole('combobox')[0], { target: { value: select } });
  if (typed) fireEvent.change(screen.getByPlaceholderText('example.com'), { target: { value: typed } });
  fireEvent.click(screen.getByRole('button', { name: /start migration/i })); await flush();
}

beforeEach(() => {
  vi.clearAllMocks();
  apiMocks.fetchDomains.mockResolvedValue([{ host: 'site.test' }]);
  apiMocks.migrateSite.mockResolvedValue({ status: 'done', domain: 'site.test', files_sync: 'ok', db_import: 'ok' });
});

describe('SSH migration target and warnings', () => {
  // F73296: a new domain was sent like an existing one and never added to UWAS.
  it('asks for a new domain to be created', async () => {
    await migrate('__new__', 'new.test');
    expect(apiMocks.migrateSite.mock.calls[0][0]).toMatchObject({ domain: 'new.test', create_domain: true });
  });

  it('control: an existing domain is not created', async () => {
    await migrate('site.test');
    expect(apiMocks.migrateSite.mock.calls[0][0].create_domain).toBeUndefined();
  });

  // F73297: "Migration Complete" hid what did not work.
  it('shows the problem of a finished migration', async () => {
    apiMocks.migrateSite.mockResolvedValue({ status: 'done', domain: 'site.test', files_sync: 'ok', db_import: 'ok', error: 'wp-config update failed: symlink' });
    await migrate('site.test');
    expect(screen.getByText('Migration Complete')).toBeTruthy();
    expect(screen.getByRole('alert').textContent).toMatch(/wp-config update failed/);
  });
});
