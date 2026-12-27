import { describe, it, expect, vi } from 'vitest';
import { render, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Cache from './Cache';

// F73237: the config loader refuses unknown top-level keys and the cache lives
// under "global", so the example as shown could not be saved.

const apiMocks = vi.hoisted(() => ({ triggerPurge: vi.fn(), purgeCacheForHost: vi.fn(), fetchCacheStats: vi.fn() }));
vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/hooks/useStats', () => ({ useStats: () => ({ stats: null, health: null, history: [], error: null }) }));

describe('Redis example on the Cache page', () => {
  it('nests cache.redis under global', async () => {
    apiMocks.fetchCacheStats.mockResolvedValue({ enabled: false });
    const { container } = render(<MemoryRouter><Cache /></MemoryRouter>);
    await act(async () => {});
    const text = container.querySelector('pre')!.textContent!;
    expect(text).toContain('addr: localhost:6379'); // control
    expect(text).toMatch(/^global:\n {2}cache:\n(?: {4}.*\n)* {4}redis:\n {6}enabled: true/);
  });
});
