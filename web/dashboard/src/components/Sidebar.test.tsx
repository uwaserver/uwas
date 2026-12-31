import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router';
import Sidebar from './Sidebar';
import { setSidebarCollapsed } from '@/lib/sidebarMode';

// ── Mocks ──────────────────────────────────────────────────────────────────

const mockFetchSystem = vi.fn();
const mockFetchBranding = vi.fn();
const mockFetchFeatures = vi.fn();
const mockLogout = vi.fn().mockResolvedValue(undefined);
const mockToggleTheme = vi.fn();

vi.mock('@/lib/api', () => ({
  fetchSystem: () => mockFetchSystem(),
  fetchBranding: () => mockFetchBranding(),
  fetchFeatures: () => mockFetchFeatures(),
  logout: () => mockLogout(),
  fetchDomains: () => Promise.resolve([{ host: 'shop.example.org' }]),
}));

vi.mock('@/hooks/useTheme', () => ({
  useTheme: () => ({ theme: 'dark', toggle: mockToggleTheme }),
}));

// ── Helpers ─────────────────────────────────────────────────────────────────

function Where() {
  return <span data-testid="path">{useLocation().pathname}</span>;
}

async function renderSidebar(
  overrides?: {
    version?: string;
    branding?: Record<string, unknown>;
    features?: Record<string, unknown>;
  },
  initialEntries = ['/'],
) {
  const { version = 'v0.8.9', branding = {}, features = {} } = overrides ?? {};
  mockFetchSystem.mockResolvedValue({ version });
  mockFetchBranding.mockResolvedValue(branding);
  mockFetchFeatures.mockResolvedValue(features);

  let result: ReturnType<typeof render>;
  await act(async () => {
    result = render(
      <MemoryRouter initialEntries={initialEntries}>
        <Sidebar />
        <Where />
      </MemoryRouter>,
    );
  });
  return result!;
}

/** Click a group heading (e.g. "Sites") to toggle its sub-items. */
function expandGroup(label: string) {
  const btn = screen.getByText(label);
  fireEvent.click(btn);
}

beforeEach(() => {
  act(() => setSidebarCollapsed(false));
  localStorage.clear();
});

// ── Tests ───────────────────────────────────────────────────────────────────

describe('Sidebar', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders all navigation group headings', async () => {
    await renderSidebar();

    const groups = ['Dashboard', 'Sites', 'Apps & Data', 'Server', 'Performance', 'Security', 'System'];
    for (const group of groups) {
      expect(screen.getByText(group)).toBeInTheDocument();
    }
  });

  it('shows navigation links when their group is expanded', async () => {
    await renderSidebar();

    // Groups start collapsed — expand them
    expandGroup('Sites');
    expect(screen.getByText('Domains')).toBeInTheDocument();
    expect(screen.getByText('DNS')).toBeInTheDocument();
    expect(screen.getByText('Certificates')).toBeInTheDocument();

    expandGroup('Apps & Data');
    expect(screen.getByText('PHP')).toBeInTheDocument();
    expect(screen.getByText('Applications')).toBeInTheDocument();
    expect(screen.getByText('Database')).toBeInTheDocument();

    expandGroup('Performance');
    expect(screen.getByText('Cache')).toBeInTheDocument();
    expect(screen.getByText('Metrics')).toBeInTheDocument();
    expect(screen.getByText('Logs')).toBeInTheDocument();

    expandGroup('System');
    expect(screen.getByText('Backups')).toBeInTheDocument();
    expect(screen.getByText('Settings')).toBeInTheDocument();
    expect(screen.getByText('About')).toBeInTheDocument();
  });

  it('toggles group collapse on button click', async () => {
    await renderSidebar();

    // Sites group starts collapsed
    expect(screen.queryByText('Domains')).not.toBeInTheDocument();

    expandGroup('Sites');
    expect(screen.getByText('Domains')).toBeInTheDocument();

    // Click again to collapse
    expandGroup('Sites');
    expect(screen.queryByText('Domains')).not.toBeInTheDocument();
  });

  it('auto-expands group when a child route is active', async () => {
    await renderSidebar({}, ['/dns']); // /dns → Sites group

    await waitFor(() => {
      expect(screen.getByText('DNS')).toBeInTheDocument();
    });
  });

  it('renders version badge from API', async () => {
    await renderSidebar();

    await waitFor(() => {
      expect(screen.getByText('v0.8.9')).toBeInTheDocument();
    });
  });

  it('renders branding name from API', async () => {
    await renderSidebar({ branding: { name: 'MyServer' } });

    await waitFor(() => {
      expect(screen.getByText('MyServer')).toBeInTheDocument();
    });
  });

  it('renders custom logo when branding provides logo_url', async () => {
    await renderSidebar({ branding: { logo_url: '/custom-logo.svg', name: 'MyServer' } });

    const img = await screen.findByRole('img');
    expect(img).toHaveAttribute('src', '/custom-logo.svg');
  });

  it('marks a nav item when its feature is disabled', async () => {
    await renderSidebar({
      features: { apps: { enabled: false, reason: 'license limit' } },
    });

    await waitFor(() => {
      expandGroup('Apps & Data');
    });

    const appsLink = screen.getByText('Applications').closest('a');
    expect(appsLink).toHaveTextContent('off');
    expect(appsLink).toHaveAttribute('title', expect.stringContaining('license limit'));
    // The page can still be opened, so its name stays fully readable.
    expect(appsLink?.className).not.toContain('opacity');
  });

  it('renders theme toggle and logout buttons', async () => {
    await renderSidebar();

    expect(screen.getByText('Light Mode')).toBeInTheDocument(); // dark theme → shows "Light Mode"
    expect(screen.getByText('Logout')).toBeInTheDocument();
  });

  it('calls theme toggle on button click', async () => {
    await renderSidebar();

    fireEvent.click(screen.getByText('Light Mode'));
    expect(mockToggleTheme).toHaveBeenCalledTimes(1);
  });

  it('calls logout on logout button click', async () => {
    await renderSidebar();

    await act(async () => {
      fireEvent.click(screen.getByText('Logout'));
    });
    expect(mockLogout).toHaveBeenCalledTimes(1);
  });

  it('shows mobile menu toggle button', async () => {
    await renderSidebar();

    const toggleBtn = screen.getByLabelText('Toggle menu');
    expect(toggleBtn).toBeInTheDocument();

    // Sidebar starts translated off-screen on mobile
    const aside = document.querySelector('aside');
    expect(aside?.className).toContain('-translate-x-full');
  });

  it('opens mobile menu when toggle button is clicked', async () => {
    await renderSidebar();
    fireEvent.click(screen.getByLabelText('Toggle menu'));

    const aside = document.querySelector('aside');
    expect(aside?.className).toContain('translate-x-0');
  });

  it('closes mobile menu when backdrop is clicked', async () => {
    await renderSidebar();

    // Open
    fireEvent.click(screen.getByLabelText('Toggle menu'));
    expect(document.querySelector('aside')?.className).toContain('translate-x-0');

    // Backdrop exists
    const backdrops = document.querySelectorAll('.fixed.inset-0');
    // One may be the backdrop, another the sidebar's own wrapper
    const backdrop = Array.from(backdrops).find(
      (el) => el.tagName === 'DIV' && !el.querySelector('aside'),
    );
    expect(backdrop).toBeInTheDocument();

    // Click backdrop
    fireEvent.click(backdrop!);
    expect(document.querySelector('aside')?.className).toContain('-translate-x-full');
  });

  it('closes mobile menu when a nav link is clicked', async () => {
    await renderSidebar();

    // Open mobile menu
    fireEvent.click(screen.getByLabelText('Toggle menu'));

    // Expand a group
    expandGroup('System');
    // Click About link (inside the group)
    fireEvent.click(screen.getByText('About'));

    // Sidebar should close
    expect(document.querySelector('aside')?.className).toContain('-translate-x-full');
  });
});

// branding.footer_text was editable in Settings and typed in the API client,
// and nothing ever rendered it — the one branding field that did nothing.
describe('branding.footer_text', () => {
  it('renders the configured footer text', async () => {
    await renderSidebar({ branding: { footer_text: 'Powered by DGN Teknoloji' } });
    expect(screen.getByText('Powered by DGN Teknoloji')).toBeInTheDocument();
  });

  it('renders nothing when unset', async () => {
    await renderSidebar({ branding: {} });
    expect(screen.queryByText(/Powered by/)).not.toBeInTheDocument();
  });
});

// The debug control used to float at right-3 top-3, on top of the fixed
// system stats bar — covering the version number at that bar's right end on
// every page. It belongs in the sidebar footer with the other always-present
// controls.
describe('debug log control', () => {
  it('is rendered in the sidebar', async () => {
    await renderSidebar();
    expect(screen.getByLabelText('Toggle debug log')).toBeInTheDocument();
    expect(screen.getByText('Debug log')).toBeInTheDocument();
  });

  it('does not float over the page', async () => {
    await renderSidebar();
    const toggle = screen.getByLabelText('Toggle debug log');

    const aside = toggle.closest('aside');
    expect(aside).not.toBeNull();

    // Nothing between the control and the sidebar may pin itself to the
    // viewport. The <aside> itself is fixed on purpose — that is the sidebar
    // chrome — so the walk stops there.
    for (let el = toggle as HTMLElement | null; el && el !== aside; el = el.parentElement) {
      expect(el.className).not.toMatch(/\bfixed\b/);
    }
  });
});

describe('menu state', () => {
  const current = () => screen.getAllByRole('link').filter(l => l.getAttribute('aria-current') === 'page').map(l => l.textContent);
  const group = (name: string) => screen.getByRole('button', { name });

  it('marks only the page itself, not one whose address starts the same', async () => {
    await renderSidebar({}, ['/php-config']);
    expect(current()).toEqual(['PHP Config']);
  });

  it('marks Domains on a domain detail page', async () => {
    await renderSidebar({}, ['/domains/example.com']);
    expect(current()).toEqual(['Domains']);
  });

  it('remembers the groups the operator opened and closed', async () => {
    const first = await renderSidebar();
    expandGroup('Sites');
    expandGroup('Server');
    expandGroup('Sites');
    first.unmount();

    await renderSidebar();
    expect(group('Server')).toHaveAttribute('aria-expanded', 'true');
    expect(group('Sites')).toHaveAttribute('aria-expanded', 'false');
  });

  it('starts closed when the remembered groups are damaged', async () => {
    localStorage.setItem('uwas-sidebar-groups', '{not json');
    await renderSidebar();
    expect(group('Sites')).toHaveAttribute('aria-expanded', 'false');
  });

  it('collapses to icons that still reach every page', async () => {
    await renderSidebar();
    fireEvent.click(screen.getByLabelText('Collapse menu'));
    expect(document.documentElement).toHaveClass('sidebar-rail');
    expect(localStorage.getItem('uwas-sidebar-collapsed')).toBe('1');

    fireEvent.click(group('System'));
    expect(screen.getByText('Setup Wizard').closest('a')).toHaveFocus(); // opened from the keyboard
    fireEvent.click(screen.getByText('About'));
    expect(screen.getByTestId('path')).toHaveTextContent('/about');
    expect(screen.queryByText('About')).not.toBeInTheDocument();
  });
});

describe('quick search', () => {
  it('opens with Ctrl+K and goes to the page a keyword names', async () => {
    await renderSidebar();
    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true });
    const input = screen.getByRole('combobox');
    expect(input).toHaveFocus();
    fireEvent.change(input, { target: { value: 'ssl' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(screen.getByTestId('path')).toHaveTextContent('/certificates');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    // The group of the page opens too.
    expect(screen.getByText('Certificates')).toBeInTheDocument();
  });

  it('finds a configured site', async () => {
    await renderSidebar();
    await act(async () => { fireEvent.click(screen.getByLabelText('Quick search')); });
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'shop' } });
    fireEvent.click(screen.getByText('shop.example.org'));
    expect(screen.getByTestId('path')).toHaveTextContent('/domains/shop.example.org');
  });

  it('leaves Ctrl+K to a text field such as the terminal', async () => {
    await renderSidebar();
    const field = document.body.appendChild(document.createElement('textarea'));
    fireEvent.keyDown(field, { key: 'k', ctrlKey: true });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    field.remove();
  });

  it('says so when nothing matches, and Escape closes it', async () => {
    await renderSidebar();
    await act(async () => { fireEvent.click(screen.getByLabelText('Quick search')); });
    const input = screen.getByRole('combobox');
    fireEvent.change(input, { target: { value: 'zzz' } });
    expect(screen.getByRole('status')).toHaveTextContent('Nothing matches');
    fireEvent.keyDown(input, { key: 'Enter' });
    fireEvent.keyDown(input, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByTestId('path')).toHaveTextContent('/');
  });
});
