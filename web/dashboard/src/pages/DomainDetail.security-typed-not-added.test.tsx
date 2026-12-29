import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { useEffect } from 'react';
import { MemoryRouter, Routes, Route, useNavigate } from 'react-router';
import DomainDetail from './DomainDetail';

// F73690: a path, address or user typed into an "add" field of the Security tab,
// but not added with + or Enter, was dropped by Save, which said "saved". So was
// a listed user whose password had been emptied.

const apiMocks = vi.hoisted(() => ({
  fetchDomainDetail: vi.fn(),
  updateDomain: vi.fn(),
  fetchDomainStats: vi.fn(),
  fetchDiskUsage: vi.fn(),
  fetchDomainAnalytics: vi.fn(),
  fetchWPSites: vi.fn(),
  wpSecurityStatus: vi.fn(),
  wpHarden: vi.fn(),
  wpListUsers: vi.fn(),
  wpChangePassword: vi.fn(),
  wpUpdateCore: vi.fn(),
  wpUpdatePlugins: vi.fn(),
  wpFixPermissions: vi.fn(),
  wpToggleDebug: vi.fn(),
  wpErrorLog: vi.fn(),
  wpOptimizeDB: vi.fn(),
  wpPluginAction: vi.fn(),
  previewCacheControl: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);

const settle = () => act(async () => {
  for (let i = 0; i < 20; i++) await Promise.resolve();
});

const page = () => (
  <MemoryRouter initialEntries={['/domains/a.example']}>
    <Routes><Route path="/domains/:host" element={<DomainDetail />} /></Routes>
  </MemoryRouter>
);
const stored = { waf: { enabled: false }, ip_blacklist: ['198.51.100.1'] } as Record<string, unknown>;
const openTab = async (name: RegExp) => { fireEvent.click(screen.getByRole('button', { name })); await settle(); };
const type = (placeholder: string, value: string) =>
  fireEvent.change(screen.getByPlaceholderText(placeholder), { target: { value } });
const save = async () => {
  fireEvent.click(screen.getByRole('button', { name: /Save Security Settings/ }));
  await settle();
};
const sent = () => apiMocks.updateDomain.mock.calls.at(-1)?.[1];

describe('values typed on the Security tab but not added', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDomainStats.mockResolvedValue({});
    apiMocks.fetchDomainAnalytics.mockResolvedValue(null);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 0, human: '—' });
    apiMocks.fetchWPSites.mockResolvedValue([]);
    apiMocks.updateDomain.mockResolvedValue({ status: 'ok' });
    apiMocks.fetchDomainDetail.mockImplementation(async (host: string) => ({
      host, type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a', security: { ...stored },
      basic_auth: { enabled: true, users: { ann: 'pw1' } },
    }));
  });

  it('control: an untouched form saves the stored values', async () => {
    render(page()); await settle(); await openTab(/^\s*Security/);
    expect(screen.queryByText('Unsaved changes')).toBeNull();
    await save();
    expect(sent()).toMatchObject({ security: { ip_blacklist: ['198.51.100.1'], blocked_paths: [] }, basic_auth: { users: { ann: 'pw1' } } });
  });

  it('are unsaved changes, and Save stores them', async () => {
    render(page()); await settle(); await openTab(/^\s*Security/);
    type('10.0.0.0/8', ' 203.0.113.9 ');
    type('.env', '/private');
    type('new username', 'bob');
    type('new password', 'pw2');
    expect(screen.getByText('Unsaved changes')).toBeTruthy();
    await save();
    expect(sent()).toMatchObject({
      security: { ip_blacklist: ['198.51.100.1', '203.0.113.9'], blocked_paths: ['/private'] },
      basic_auth: { enabled: true, users: { ann: 'pw1', bob: 'pw2' } },
    });
    expect(screen.getByText('203.0.113.9')).toBeTruthy();
    expect((screen.getByPlaceholderText('10.0.0.0/8') as HTMLInputElement).value).toBe('');
    expect(screen.queryByText('Unsaved changes')).toBeNull();
    await save();
    expect(sent().security.ip_blacklist).toEqual(['198.51.100.1', '203.0.113.9']);
  });

  it('half an account is refused instead of left out', async () => {
    render(page()); await settle(); await openTab(/^\s*Security/);
    type('new username', 'bob');
    await save();
    expect(sent()).toBeUndefined();
    expect(screen.getByText(/bob needs a password/)).toBeTruthy();
    type('new username', '');
    type('password', '');
    await save();
    expect(sent()).toBeUndefined();
    expect(screen.getByText(/ann needs a password/)).toBeTruthy();
  });

  it('keeps an edit made while the save is running', async () => {
    let done: (v: unknown) => void = () => {};
    apiMocks.updateDomain.mockImplementation(() => new Promise(r => { done = r; }));
    render(page()); await settle(); await openTab(/^\s*Security/);
    type('10.0.0.0/8', '203.0.113.9');
    await save();
    type('10.0.0.0/8', '203.0.113.10');
    done({}); await settle();
    expect((screen.getByPlaceholderText('10.0.0.0/8') as HTMLInputElement).value).toBe('203.0.113.10');
    expect(screen.getByText('Unsaved changes')).toBeTruthy();
  });

  it('are not carried to another domain', async () => {
    let go: (to: string) => void = () => {};
    const Nav = () => { const nav = useNavigate(); useEffect(() => { go = nav; }, [nav]); return null; };
    render(
      <MemoryRouter initialEntries={['/domains/a.example']}>
        <Nav />
        <Routes><Route path="/domains/:host" element={<DomainDetail />} /></Routes>
      </MemoryRouter>,
    );
    await settle(); await openTab(/^\s*Security/);
    type('10.0.0.0/8', '203.0.113.9');
    act(() => go('/domains/b.example'));
    await settle();
    await save();
    expect(apiMocks.updateDomain.mock.calls.at(-1)![0]).toBe('b.example');
    expect(sent().security.ip_blacklist).toEqual(['198.51.100.1']);
  });
});
