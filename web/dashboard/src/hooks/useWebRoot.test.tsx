import { afterEach, expect, it, vi } from 'vitest';
import { renderHook, waitFor, act } from '@testing-library/react';
import { useWebRoot } from './useWebRoot';

const api = vi.hoisted(() => ({ fetchSystem: vi.fn() }));
vi.mock('@/lib/api', () => api);
afterEach(() => { vi.clearAllMocks(); });

it('returns the web root of the server', async () => {
  api.fetchSystem.mockResolvedValue({ web_root: '/srv/sites/' });
  const { result } = renderHook(() => useWebRoot());
  expect(result.current).toBe('/var/www');
  await waitFor(() => expect(result.current).toBe('/srv/sites'));
});

it('keeps the default when the request fails', async () => {
  api.fetchSystem.mockRejectedValue(new Error('offline'));
  const { result } = renderHook(() => useWebRoot());
  await act(async () => {});
  expect(result.current).toBe('/var/www');
});
