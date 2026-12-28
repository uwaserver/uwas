import { beforeEach, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Topology from './Topology';

// F73440: the certificate list answers admins only. For a reseller or a user
// that one refusal replaced the whole page, their own domains included.

const api = vi.hoisted(() => ({ fetchDomains: vi.fn(), fetchCerts: vi.fn(), fetchDomainPHPInstances: vi.fn() }));
vi.mock('@/lib/api', () => api);
vi.mock('@xyflow/react', () => ({
  ReactFlow: ({ defaultNodes }: { defaultNodes: { id: string; data: { label: string } }[] }) =>
    <ul>{defaultNodes.map(n => <li key={n.id}>{n.data.label}</li>)}</ul>,
  Background: () => null, Controls: () => null, Position: {}, MarkerType: {},
}));
vi.mock('@xyflow/react/dist/style.css', () => ({}));

beforeEach(() => {
  api.fetchDomains.mockReset().mockResolvedValue([{ host: 'a.example', type: 'static', ssl: 'auto' }]);
  api.fetchCerts.mockReset().mockResolvedValue([{ host: 'a.example', status: 'active' }]);
  api.fetchDomainPHPInstances.mockReset().mockResolvedValue([]);
});
const mount = async () => { render(<MemoryRouter><Topology /></MemoryRouter>); await act(async () => {}); };

it('shows a non-admin their domains, without a guess about the certificate', async () => {
  api.fetchCerts.mockRejectedValue(new Error('admin required'));
  await mount();
  const node = screen.getByText(/a\.example/);
  expect(node.textContent).not.toMatch(/⏳|🔒/);
  expect(screen.queryByText(/Failed to load/)).toBeNull();
});

it('control: an admin sees the certificate state', async () => {
  await mount();
  expect(screen.getByText(/a\.example/).textContent).toContain('🔒');
});

it('control: any other failure is still reported', async () => {
  api.fetchCerts.mockRejectedValue(new Error('upstream 502'));
  await mount();
  expect(screen.getByText(/upstream 502/)).toBeTruthy();
});
