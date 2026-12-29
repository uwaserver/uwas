import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Users from './Users';

// F73594: sftp takes an unbracketed IPv6 address for host:path, so the shown
// command went to a host named "2001".

const apiMocks = vi.hoisted(() => ({
  fetchUsers: vi.fn(), createUser: vi.fn(), deleteUser: vi.fn(),
  fetchDomains: vi.fn(), fetchApps: vi.fn(),
  fetchSSHKeys: vi.fn(), addSSHKey: vi.fn(), deleteSSHKey: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const flush = () => act(async () => {});

describe('Users: connect command with an IPv6 server', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchUsers.mockResolvedValue([]);
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'a.example' }]);
    apiMocks.fetchApps.mockResolvedValue([]);
  });

  it.each([['22', 'sftp u@[2001:db8::1]'], ['2222', 'sftp -P 2222 u@[2001:db8::1]']])('port %s', async (port, command) => {
    apiMocks.createUser.mockResolvedValue({ username: 'u', password: 'p', server_ip: '2001:db8::1', port, web_dir: '/w' });
    render(<MemoryRouter><Users /></MemoryRouter>);
    await flush();
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'a.example' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create User' }));
    await flush();
    expect(screen.getByText(command)).toBeTruthy();
    expect(screen.getByText(new RegExp(`Host: 2001:db8::1, Port: ${port}$`))).toBeTruthy();
  });
});
