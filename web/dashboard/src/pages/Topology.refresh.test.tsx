import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Topology from './Topology';

const apiMocks = vi.hoisted(() => ({ fetchDomains: vi.fn(), fetchCerts: vi.fn(), fetchDomainPHPInstances: vi.fn() }));
vi.mock('@/lib/api', () => apiMocks);
// jsdom has no layout, so stand in for the flow: like the real one it reads
// defaultNodes only when it mounts.
vi.mock('@xyflow/react', async () => {
  const { useState } = await import('react');
  type N = { id: string; data: { label: string } };
  return {
    ReactFlow: ({ defaultNodes }: { defaultNodes: N[] }) => {
      const [nodes] = useState(defaultNodes);
      return <ul>{nodes.map(n => <li key={n.id}>{n.data.label.split('\n')[0]}</li>)}</ul>;
    },
    Background: () => null, Controls: () => null, Position: {}, MarkerType: {},
  };
});
vi.mock('@xyflow/react/dist/style.css', () => ({}));
const flush = () => act(async () => {});
const site = (host: string) => ({ host, type: 'static', ssl: 'off' });

beforeEach(() => {
  apiMocks.fetchDomains.mockReset().mockResolvedValue([site('a.example')]);
  apiMocks.fetchCerts.mockReset().mockResolvedValue([]);
  apiMocks.fetchDomainPHPInstances.mockReset().mockResolvedValue([]);
});
const mount = async () => { render(<MemoryRouter><Topology /></MemoryRouter>); await flush(); };

// F73208
it('shows a domain added since the page was opened after Refresh', async () => {
  await mount();
  expect(screen.getByText('a.example')).toBeTruthy(); // control
  apiMocks.fetchDomains.mockResolvedValue([site('a.example'), site('b.example')]);
  fireEvent.click(screen.getByRole('button', { name: /refresh/i })); await flush();
  expect(screen.getByText('b.example')).toBeTruthy();
});

it('does not report a failed load as "No domains yet"', async () => {
  apiMocks.fetchDomains.mockRejectedValue(new Error('panel unreachable'));
  await mount();
  expect(screen.queryByText('No domains yet')).toBeNull();
  expect(screen.getByText(/panel unreachable/)).toBeTruthy();
});
