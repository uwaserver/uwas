import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Certificates from './Certificates';

// F73082: the API reports "error" for a manual certificate whose files did
// not load. The page showed it as "None" and summarised it as "Not issued
// yet", though nothing will ever issue it.

const api = vi.hoisted(() => ({ fetchCerts: vi.fn(), renewCert: vi.fn(), uploadCert: vi.fn(), fetchFeatures: vi.fn() }));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const cert = (host: string, status: string, extra = {}) => ({
  host, domain: 'site.example', main_host: 'site.example', ssl_mode: 'manual', issuer: 'Manual', status, ...extra,
});
const show = async (certs: unknown[]) => {
  api.fetchCerts.mockResolvedValue(certs);
  render(<MemoryRouter><Certificates /></MemoryRouter>);
  await act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
};

describe('Certificates: a manual certificate that did not load', () => {
  beforeEach(() => { vi.clearAllMocks(); api.fetchFeatures.mockResolvedValue({}); });

  it('control: a pending hostname is "Not issued yet"', async () => {
    await show([cert('site.example', 'pending', { ssl_mode: 'auto' })]);
    expect(screen.getByText('Not issued yet: site.example')).toBeTruthy();
    expect(screen.queryByText('Load failed')).toBeNull();
  });

  it('says so in the card and in the hostname row', async () => {
    await show([cert('site.example', 'error')]);
    expect(screen.queryAllByText('Load failed')).toHaveLength(2);
    expect(screen.queryByText('Certificate files not loaded: site.example')).not.toBeNull();
  });

  it('is named before a hostname that is only pending', async () => {
    await show([cert('site.example', 'error'), cert('www.site.example', 'pending')]);
    expect(screen.queryByText('Certificate files not loaded: site.example')).not.toBeNull();
  });
});
