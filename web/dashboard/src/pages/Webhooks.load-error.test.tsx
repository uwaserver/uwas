import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Webhooks from './Webhooks';

const apiMocks = vi.hoisted(() => ({
  fetchWebhooks: vi.fn(), createWebhook: vi.fn(), deleteWebhook: vi.fn(), testWebhook: vi.fn(), fetchFeatures: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});
const mount = async () => { render(<MemoryRouter><Webhooks /></MemoryRouter>); await flush(); };

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset().mockResolvedValue({}));
});

// F73735: a list that could not be loaded read "No webhooks configured", which
// invites adding the same webhook a second time.
it('does not say there are no webhooks when the list failed to load', async () => {
  apiMocks.fetchWebhooks.mockRejectedValueOnce(new Error('upstream 502')).mockResolvedValue([]);
  await mount();
  expect(screen.getByText('upstream 502')).toBeTruthy();
  expect(screen.queryByText('No webhooks configured')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: /Refresh/ }));
  await flush();
  expect(screen.getByText('No webhooks configured')).toBeTruthy();
});

it('control: an empty list says so, also after a refused create', async () => {
  apiMocks.fetchWebhooks.mockResolvedValue([]);
  apiMocks.createWebhook.mockRejectedValue(new Error('URL is not allowed'));
  await mount();
  expect(screen.getByText('No webhooks configured')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: /Add Webhook/ }));
  fireEvent.change(screen.getByPlaceholderText('https://example.com/webhook'), { target: { value: 'https://127.0.0.1/' } });
  fireEvent.click(screen.getByRole('button', { name: /Create/ }));
  await flush();
  expect(screen.getByText('URL is not allowed')).toBeTruthy();
  expect(screen.getByText('No webhooks configured')).toBeTruthy();
});
