import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import CloneStaging from './CloneStaging';

// #172: after a successful clone the refreshed list contains the new target;
// the "already exists" warning must not appear next to "Clone Complete".
// The suggested target is selected on focus so typing replaces it.

const apiMocks = vi.hoisted(() => ({ fetchDomains: vi.fn(), cloneSite: vi.fn() }));
vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/lib/clipboard', () => ({ copyText: vi.fn() }));

describe('CloneStaging result', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchDomains
      .mockResolvedValueOnce([{ host: 'a.com', type: 'static', aliases: null }])
      .mockResolvedValue([{ host: 'a.com', type: 'static', aliases: null }, { host: 'staging.a.com', type: 'static', aliases: null }]);
    apiMocks.cloneSite.mockResolvedValue({
      status: 'done', source_domain: 'a.com', target_domain: 'staging.a.com', target_root: '/var/www/staging.a.com/public_html',
    });
  });

  it('shows Clone Complete without the exists warning', async () => {
    render(<CloneStaging />);
    await act(async () => {});
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'a.com' } });
    await act(async () => {});
    const input = screen.getByPlaceholderText('staging.example.com') as HTMLInputElement;
    fireEvent.focus(input);
    expect(input.selectionStart).toBe(0);
    expect(input.selectionEnd).toBe('staging.a.com'.length);

    fireEvent.click(screen.getByRole('button', { name: /Clone Site/ }));
    await act(async () => {});
    await act(async () => {});
    expect(screen.getByText('Clone Complete')).toBeTruthy();
    expect(screen.queryByText(/already exists in UWAS/)).toBeNull();
  });
});
