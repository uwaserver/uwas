import { useSyncExternalStore } from 'react';

/**
 * Whether the desktop sidebar is the narrow icon rail.
 *
 * The operator's choice is remembered. Without one, the rail is used where the
 * full menu would take a quarter of the window (1024-1279px). Below 1024px the
 * sidebar is a slide-over sheet, which is always shown in full.
 */
const STORAGE_KEY = 'uwas-sidebar-collapsed';
const DESKTOP = '(min-width: 1024px)';
const ROOMY = '(min-width: 1280px)';

function readChoice(): boolean | null {
  try {
    const v = localStorage.getItem(STORAGE_KEY);
    return v === '1' ? true : v === '0' ? false : null;
  } catch {
    return null;
  }
}

let choice = readChoice();
const listeners = new Set<() => void>();

function matches(query: string): boolean {
  return typeof window.matchMedia === 'function' ? window.matchMedia(query).matches : true;
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  const lists = typeof window.matchMedia === 'function' ? [DESKTOP, ROOMY].map(q => window.matchMedia(q)) : [];
  lists.forEach(l => l.addEventListener('change', listener));
  return () => {
    listeners.delete(listener);
    lists.forEach(l => l.removeEventListener('change', listener));
  };
}

function isCollapsed(): boolean {
  return matches(DESKTOP) && (choice ?? !matches(ROOMY));
}

export function setSidebarCollapsed(collapsed: boolean) {
  choice = collapsed;
  try {
    localStorage.setItem(STORAGE_KEY, collapsed ? '1' : '0');
  } catch {
    // Preference storage may be blocked; the choice still holds for this page.
  }
  listeners.forEach(l => l());
}

export const useSidebarCollapsed = () => useSyncExternalStore(subscribe, isCollapsed, () => false);
