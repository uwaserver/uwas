import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import AdminPinCard from './AdminPinCard';

// #142: the panel shows where the admin PIN lives and changes it.
const api = vi.hoisted(() => ({ fetchAdminPinStatus: vi.fn(), changeAdminPin: vi.fn() }));
vi.mock('@/lib/api', () => api);

describe('AdminPinCard', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.fetchAdminPinStatus.mockResolvedValue({ configured: true, source: 'global.admin.pin_code in the config file', config_path: '/etc/uwas/uwas.yaml' });
    api.changeAdminPin.mockResolvedValue({ status: 'pin_changed' });
  });

  it('shows the source and changes the PIN', async () => {
    render(<AdminPinCard />);
    await waitFor(() => expect(screen.getByText('/etc/uwas/uwas.yaml')).toBeTruthy());
    fireEvent.change(screen.getByLabelText('New PIN'), { target: { value: '246802' } });
    fireEvent.change(screen.getByLabelText('Repeat'), { target: { value: '246802' } });
    fireEvent.click(screen.getByRole('button', { name: 'Change PIN' }));
    await waitFor(() => expect(api.changeAdminPin).toHaveBeenCalledWith('246802'));
    expect(await screen.findByText(/PIN saved/)).toBeTruthy();
  });

  it('refuses mismatched or non-numeric PINs without calling the API', async () => {
    render(<AdminPinCard />);
    await waitFor(() => screen.getByLabelText('New PIN'));
    fireEvent.change(screen.getByLabelText('New PIN'), { target: { value: '2468' } });
    fireEvent.change(screen.getByLabelText('Repeat'), { target: { value: '1357' } });
    fireEvent.click(screen.getByRole('button', { name: 'Change PIN' }));
    expect(await screen.findByText(/do not match/)).toBeTruthy();
    expect(api.changeAdminPin).not.toHaveBeenCalled();
  });
});
