import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Certificates from './Certificates';

// #178: a certificate that is active but expires within 7 days must not be
// summarised as "Pending" next to hostname rows that all read Active.

const api = vi.hoisted(() => ({
  fetchCerts: vi.fn(), renewCert: vi.fn(), uploadCert: vi.fn(), fetchFeatures: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

const cert = (host: string, extra: Record<string, unknown>) => ({
  host, domain: 'site.example', main_host: 'site.example', ssl_mode: 'manual', issuer: 'self', ...extra,
});

describe('certificate group summary', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.fetchFeatures.mockResolvedValue({});
  });

  it('says "Expiring soon" and names the hosts for active short-lived certs', async () => {
    api.fetchCerts.mockResolvedValue([
      cert('site.example', { status: 'active', days_left: 2, expiry: '2026-12-09T00:00:00Z' }),
      cert('www.site.example', { status: 'active', days_left: 2, expiry: '2026-12-09T00:00:00Z' }),
    ]);
    render(<MemoryRouter><Certificates /></MemoryRouter>); await flush();
    expect(screen.getByText('Expiring soon')).toBeTruthy();
    expect(screen.queryByText('Pending')).toBeNull();
    expect(screen.getByText('Expires within 7 days: site.example, www.site.example')).toBeTruthy();
  });

  it('keeps Pending for a hostname that is not issued, naming it', async () => {
    api.fetchCerts.mockResolvedValue([
      cert('site.example', { status: 'active', days_left: 80 }),
      cert('www.site.example', { status: 'pending' }),
    ]);
    render(<MemoryRouter><Certificates /></MemoryRouter>); await flush();
    expect(screen.getByText('Not issued yet: www.site.example')).toBeTruthy();
  });
});
