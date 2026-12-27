import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import AdminUsers from './AdminUsers';

// F73253: a reseller or user can manage only assigned domains, but the page had
// no field to assign any, so every account made here could manage nothing.

const api = vi.hoisted(() => ({
  fetchAdminUsers: vi.fn(), createAdminUser: vi.fn(), setAdminUserDomains: vi.fn(),
  deleteAdminUser: vi.fn(), changeAdminPassword: vi.fn(), regenAdminApiKey: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const user = (username: string, role: string, domains: string[]) =>
  ({ username, role, email: '', domains, created_at: '2026-01-01T00:00:00Z' });
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } });

describe('AdminUsers: assigning domains', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    api.fetchAdminUsers.mockResolvedValue([user('boss', 'admin', []), user('shop', 'reseller', ['a.example'])]);
    api.createAdminUser.mockResolvedValue({ username: 'new', api_key: 'k' });
    api.setAdminUserDomains.mockResolvedValue({ status: 'updated' });
    render(<AdminUsers />);
    await flush();
  });

  const fillForm = () => {
    fireEvent.click(screen.getByRole('button', { name: 'Add User' }));
    type(document.querySelector('input[type=text]') as HTMLElement, 'new');
    type(document.querySelector('input[type=password]') as HTMLElement, 'Secret-1234');
  };
  const create = async () => { fireEvent.click(screen.getByRole('button', { name: 'Create' })); await flush(); };

  it('control: creates a user', async () => {
    fillForm();
    await create();
    expect(api.createAdminUser).toHaveBeenCalledWith(expect.objectContaining({ username: 'new', role: 'user' }));
  });

  it('creates a user with domains', async () => {
    fillForm();
    type(screen.getByLabelText('Domains'), 'a.example, b.example  c.example,');
    await create();
    expect(api.createAdminUser).toHaveBeenCalledWith(expect.objectContaining({ domains: ['a.example', 'b.example', 'c.example'] }));
  });

  it('sends no domains for an admin, who manages all', async () => {
    fillForm();
    type(screen.getByLabelText('Domains'), 'a.example');
    type(screen.getByRole('combobox'), 'admin');
    expect(screen.queryByLabelText('Domains')).toBeNull();
    await create();
    expect(api.createAdminUser.mock.calls[0][0].domains).toBeUndefined();
  });

  it('changes and clears the domains of an existing user', async () => {
    const edit = async (value: string) => {
      fireEvent.click(screen.getByRole('button', { name: 'Assign domains to shop' }));
      const field = screen.getByLabelText('Domains for shop') as HTMLInputElement;
      expect(field.value).toBe('a.example');
      type(field, value);
      fireEvent.click(screen.getByRole('button', { name: 'Save' }));
      await flush();
    };
    expect(screen.queryByRole('button', { name: 'Assign domains to boss' })).toBeNull();
    await edit('a.example, b.example');
    expect(api.setAdminUserDomains).toHaveBeenLastCalledWith('shop', ['a.example', 'b.example']);
    await edit('');
    expect(api.setAdminUserDomains).toHaveBeenLastCalledWith('shop', []);
  });
});
