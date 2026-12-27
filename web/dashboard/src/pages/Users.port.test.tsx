import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Users from './Users';

// F73252: the connect command and the client hint always used port 22, also
// where sshd listens elsewhere.

const apiMocks = vi.hoisted(() => ({
  fetchUsers: vi.fn(), createUser: vi.fn(), deleteUser: vi.fn(),
  fetchDomains: vi.fn(), fetchApps: vi.fn(),
  fetchSSHKeys: vi.fn(), addSSHKey: vi.fn(), deleteSSHKey: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const flush = () => act(async () => {});

describe('Users: port of a new account', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchUsers.mockResolvedValue([]);
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'a.example' }]);
    apiMocks.fetchApps.mockResolvedValue([]);
  });

  it.each([['22', 'sftp u@203.0.113.10'], ['2222', 'sftp -P 2222 u@203.0.113.10']])('port %s', async (port, command) => {
    apiMocks.createUser.mockResolvedValue({ username: 'u', password: 'p', server_ip: '203.0.113.10', port, web_dir: '/w' });
    render(<MemoryRouter><Users /></MemoryRouter>);
    await flush();
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'a.example' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create User' }));
    await flush();
    expect(screen.getByText(command)).toBeTruthy();
    expect(screen.getByText(new RegExp(`Port: ${port}$`))).toBeTruthy();
  });
});
