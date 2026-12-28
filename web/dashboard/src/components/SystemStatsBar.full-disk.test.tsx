import { expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import SystemStatsBar from './SystemStatsBar';

// F73434: 0 bytes free was read as "unknown", so the red percentage went away
// at the moment the disk was full.

const fetchSystem = vi.hoisted(() => vi.fn());
vi.mock('@/lib/api', () => ({ fetchSystem }));

it.each([
  [0, '100%'],
  [5_000_000_000, '95%'], // control
  [undefined, null], // control: not reported by the server
])('disk with %s bytes free shows %s', async (free, want) => {
  fetchSystem.mockResolvedValue({ cpus: 1, disk_total_bytes: 100_000_000_000, disk_free_bytes: free, disk_total_human: '100 GB' });
  render(<SystemStatsBar />);
  await act(async () => {});
  const pct = screen.getByTitle('Disk usage').querySelector('.text-red-400');
  expect(pct?.textContent?.trim() ?? null).toBe(want);
});
