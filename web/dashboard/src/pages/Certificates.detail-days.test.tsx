import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Certificates from './Certificates';

// F73238: the details panel read days_left 0 of a host without a certificate as
// "0 days" (the card was fixed for #156).

const api = vi.hoisted(() => ({ fetchCerts: vi.fn(), renewCert: vi.fn(), uploadCert: vi.fn(), fetchFeatures: vi.fn() }));
vi.mock('@/lib/api', () => api);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

async function details(cert: Record<string, unknown>) {
  api.fetchCerts.mockResolvedValue([{ host: 'a.example', domain: 'a.example', main_host: 'a.example', ...cert }]);
  render(<MemoryRouter><Certificates /></MemoryRouter>);
  await flush();
  fireEvent.click(screen.getByRole('button', { name: /View Details/ }));
  await flush();
}

describe('certificate details without a certificate', () => {
  beforeEach(() => vi.clearAllMocks());

  it('control: shows the days of an issued certificate', async () => {
    await details({ ssl_mode: 'auto', status: 'active', days_left: 42, expiry: '2027-02-07T00:00:00Z' });
    expect(screen.getByText('42 days')).toBeTruthy();
  });

  it('shows no number while the certificate is pending or SSL is off', async () => {
    await details({ ssl_mode: 'auto', status: 'pending', days_left: 0 });
    expect(screen.queryByText('0 days')).toBeNull();
  });
});
