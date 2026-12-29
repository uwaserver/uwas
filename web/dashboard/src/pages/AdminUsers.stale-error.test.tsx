import { beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import AdminUsers from './AdminUsers';
import { ConfirmContext } from '@/components/useConfirm';

// F73769: the error of a refused password change stayed on the page after the
// second try had worked, next to "Password changed".

const api = vi.hoisted(() => ({
  fetchAdminUsers: vi.fn(), createAdminUser: vi.fn(), deleteAdminUser: vi.fn(), changeAdminPassword: vi.fn(),
  regenAdminApiKey: vi.fn(), setAdminUserDomains: vi.fn(), getAuthMode: vi.fn(), setToken: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

beforeEach(() => {
  Object.values(api).forEach(fn => fn.mockReset());
  api.fetchAdminUsers.mockResolvedValue([{ username: 'eve', role: 'user', email: '', domains: [] }]);
});

it('takes the error of a refused try away when the next one works', async () => {
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn() }}><AdminUsers /></ConfirmContext.Provider>);
  await flush();
  fireEvent.click(screen.getByTitle('Change password'));
  const save = async (pw: string) => {
    fireEvent.change(screen.getByPlaceholderText('New password'), { target: { value: pw } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await flush();
  };
  api.changeAdminPassword.mockRejectedValueOnce(new Error('password too short')).mockResolvedValueOnce({});
  await save('x');
  expect(screen.getByText('password too short')).toBeTruthy(); // control
  await save('long enough 123');
  expect(screen.getByText('Password changed for eve')).toBeTruthy(); // control
  expect(screen.queryByText('password too short')).toBeNull();
});
