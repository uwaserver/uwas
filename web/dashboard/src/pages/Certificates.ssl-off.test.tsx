import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Certificates from './Certificates';

// #156: a domain with SSL off has no certificate; its card must not show a
// red "0d" as if a certificate expired today.

const api = vi.hoisted(() => ({
  fetchCerts: vi.fn(), renewCert: vi.fn(), uploadCert: vi.fn(), fetchFeatures: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

describe('certificates for SSL-off domains', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.fetchFeatures.mockResolvedValue({});
  });

  it('shows no days-left value', async () => {
    api.fetchCerts.mockResolvedValue([
      { host: 'plain.local', domain: 'plain.local', main_host: 'plain.local', ssl_mode: 'off', status: 'none', days_left: 0 },
    ]);
    render(<MemoryRouter><Certificates /></MemoryRouter>); await flush();
    expect(screen.queryByText('0d')).toBeNull();
  });
});
