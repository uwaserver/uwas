import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Cache from './Cache';

// #159: with the global cache off, a domain whose own cache is on must not
// silently contradict "Cache not enabled".

const apiMocks = vi.hoisted(() => ({
  triggerPurge: vi.fn(),
  purgeCacheForHost: vi.fn(),
  fetchCacheStats: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/hooks/useStats', () => ({
  useStats: () => ({ stats: null, health: null, history: [], error: null }),
}));

function renderPage() {
  return render(
    <MemoryRouter>
      <Cache />
    </MemoryRouter>,
  );
}

const flush = () => act(async () => {});

describe('Cache page with the global cache off', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('names the domains whose cache setting has no effect', async () => {
    apiMocks.fetchCacheStats.mockResolvedValue({ enabled: false, message: 'cache not enabled', domains_with_cache: ['b.example'] });
    renderPage();
    await flush();
    expect(screen.getByText(/Cache not enabled/)).toBeTruthy();
    expect(screen.getByText(/The global cache is off/)).toBeTruthy();
    expect(screen.getByText('b.example')).toBeTruthy();
  });

  it('shows no warning when no domain has cache on', async () => {
    apiMocks.fetchCacheStats.mockResolvedValue({ enabled: false, message: 'cache not enabled' });
    renderPage();
    await flush();
    expect(screen.queryByText(/The global cache is off/)).toBeNull();
  });
});
