import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import DomainPreviewCard from './DomainPreviewCard';

const api = vi.hoisted(() => ({
  fetchPreviewLinks: vi.fn(),
  createPreviewLink: vi.fn(),
  revokePreviewLink: vi.fn(),
}));
vi.mock('@/lib/api', () => api);

const link = {
  token: 'abc', domain: 'shop.example.com', url: 'http://p-abc.203-0-113-7.sslip.io/',
  created: '2026-12-11T10:00:00Z', expires: '2026-12-12T10:00:00Z',
};

describe('DomainPreviewCard (#124)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.fetchPreviewLinks.mockResolvedValue([]);
    api.createPreviewLink.mockResolvedValue(link);
    api.revokePreviewLink.mockResolvedValue({ status: 'revoked' });
  });

  it('creates a link with the chosen lifetime and lists it', async () => {
    render(<DomainPreviewCard host="shop.example.com" />);
    await waitFor(() => expect(api.fetchPreviewLinks).toHaveBeenCalledWith('shop.example.com'));
    fireEvent.change(screen.getByLabelText('Preview link lifetime'), { target: { value: '72' } });
    api.fetchPreviewLinks.mockResolvedValue([link]);
    fireEvent.click(screen.getByRole('button', { name: 'Create preview link' }));
    await waitFor(() => expect(api.createPreviewLink).toHaveBeenCalledWith('shop.example.com', 72, ''));
    const a = await screen.findByRole('link', { name: /p-abc\.203-0-113-7\.sslip\.io/ });
    expect(a.getAttribute('href')).toBe(link.url);
    expect(a.getAttribute('rel')).toContain('noopener');
  });

  it('passes a custom base domain and shows server errors', async () => {
    api.createPreviewLink.mockRejectedValue(new Error('previews are served on the HTTP listener, which is not enabled'));
    render(<DomainPreviewCard host="shop.example.com" />);
    fireEvent.change(screen.getByLabelText('Preview base domain'), { target: { value: ' preview.example.net ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create preview link' }));
    await waitFor(() => expect(api.createPreviewLink).toHaveBeenCalledWith('shop.example.com', 24, 'preview.example.net'));
    expect(await screen.findByRole('alert')).toHaveTextContent('HTTP listener');
  });

  it('revokes a link', async () => {
    api.fetchPreviewLinks.mockResolvedValue([link]);
    render(<DomainPreviewCard host="shop.example.com" />);
    fireEvent.click(await screen.findByTitle('Revoke link'));
    await waitFor(() => expect(api.revokePreviewLink).toHaveBeenCalledWith('shop.example.com', 'abc'));
  });
});
