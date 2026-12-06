import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Setup from './Setup';

// #150 (setup wizard): the wizard's PHP catalog was a hardcoded 8.2–8.5, so
// PHP 8.6, which the backend installs, could not be picked in step 1.

const apiMocks = vi.hoisted(() => ({
  fetchPackages: vi.fn(),
  fetchPHP: vi.fn(),
  fetchTasks: vi.fn(),
  startSetupInstall: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

// Step 1 is the catalog (PHP versions + packages).
async function openCatalog() {
  render(<Setup />);
  await flush();
}

// Step 1 → step 2 (summary) → "Install N", which posts the chosen items.
async function clickInstall() {
  fireEvent.click(screen.getByRole('button', { name: 'Next' }));
  await flush();
  fireEvent.click(screen.getByRole('button', { name: /^Install \d+$/ }));
  await flush();
}

// PHP catalog cards are the buttons whose name contains "PHP 8.x runtime".
const phpCards = () =>
  screen.getAllByRole('button').filter(b => /PHP 8\.\d+/.test(b.textContent ?? ''));

const cardVersion = (b: HTMLElement) => /PHP (8\.\d+)/.exec(b.textContent ?? '')![1];

describe('Setup wizard PHP versions', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => {
      if (vi.isMockFunction(fn)) fn.mockReset();
    });
    apiMocks.fetchPackages.mockResolvedValue([]);
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchTasks.mockResolvedValue([]);
  });

  it('lists PHP 8.2 through 8.6', async () => {
    await openCatalog();
    expect(phpCards().map(cardVersion)).toEqual(['8.2', '8.3', '8.4', '8.5', '8.6']);
  });

  it('keeps 8.3 as the only recommended version', async () => {
    await openCatalog();
    const recommended = phpCards()
      .filter(b => /Recommended/.test(b.textContent ?? ''))
      .map(cardVersion);
    expect(recommended).toEqual(['8.3']);
  });

  it('queues PHP 8.6 for install when it is picked', async () => {
    apiMocks.startSetupInstall.mockResolvedValue({ items: [], queued: 0 });
    await openCatalog();

    const card86 = phpCards().find(b => cardVersion(b) === '8.6')!;
    fireEvent.click(card86); // 8.3 is pre-selected; 8.6 joins it
    await flush();
    await clickInstall();

    expect(apiMocks.startSetupInstall).toHaveBeenCalledTimes(1);
    expect(apiMocks.startSetupInstall.mock.calls[0][0]).toEqual(
      expect.arrayContaining([{ type: 'php', id: '8.6' }]),
    );
  });

  it('shows an installed 8.6 as installed and not selectable', async () => {
    apiMocks.fetchPHP.mockResolvedValue([{ version: '8.6.0' }]);
    await openCatalog();
    const card86 = phpCards().find(b => cardVersion(b) === '8.6')!;
    expect(card86).toBeDisabled();
    expect(card86.textContent).toMatch(/Installed/);
  });

  // Control: the versions that were already offered still queue.
  it('still queues the pre-selected PHP 8.3', async () => {
    apiMocks.startSetupInstall.mockResolvedValue({ items: [], queued: 0 });
    await openCatalog();
    await clickInstall();
    expect(apiMocks.startSetupInstall.mock.calls[0][0]).toEqual(
      expect.arrayContaining([{ type: 'php', id: '8.3' }]),
    );
  });
});
