import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Security from './Security';

// F73233: the badges in the domain header kept the state from before the save,
// so a WAF that had just been switched on was still labelled "No WAF".

const apiMocks = vi.hoisted(() => ({
  fetchSecurityStats: vi.fn(),
  fetchSecurityBlocked: vi.fn(),
  fetchDomains: vi.fn(),
  fetchDomainDetail: vi.fn(),
  updateDomain: vi.fn(),
  fetchFeatures: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

describe('Security page badges', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchFeatures.mockResolvedValue({});
    apiMocks.fetchSecurityStats.mockResolvedValue({ waf_blocked: 0, bot_blocked: 0, rate_blocked: 0, hotlink_blocked: 0, total_blocked: 0 });
    apiMocks.fetchSecurityBlocked.mockResolvedValue([]);
    apiMocks.fetchDomains.mockResolvedValue([{ id: 'd1', host: 'x.com', type: 'static', ssl: 'off' }]);
    apiMocks.fetchDomainDetail.mockResolvedValue({
      host: 'x.com', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/x', security: { waf: { enabled: false } },
    });
  });

  async function toggleAndSave() {
    render(<Security />);
    await flush();
    fireEvent.click(screen.getByRole('button', { name: /per-domain/i }));
    await flush();
    fireEvent.click(screen.getByText('x.com'));
    await flush();
    expect(screen.getByText('No WAF')).toBeTruthy(); // control
    fireEvent.click(screen.getByText('WAF (Web Application Firewall)').parentElement!.parentElement!.querySelector('button')!);
    fireEvent.click(screen.getByRole('button', { name: /Save Security Settings/ }));
    await flush();
  }

  it('follow a successful save', async () => {
    apiMocks.updateDomain.mockResolvedValue({});
    await toggleAndSave();
    expect(screen.queryByText('No WAF')).toBeNull();
  });

  it('stay as stored when the save fails', async () => {
    apiMocks.updateDomain.mockRejectedValue(new Error('refused'));
    await toggleAndSave();
    expect(screen.getByText('No WAF')).toBeTruthy();
  });
});
