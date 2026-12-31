import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { NavLink, useLocation, useNavigate } from 'react-router';
import { ChevronRight, LogOut, Menu, Moon, PanelLeftClose, PanelLeftOpen, Search, Sun, X } from 'lucide-react';
import { fetchBranding, fetchFeatures, fetchSystem, logout, type BrandingConfig, type FeaturesMap } from '@/lib/api';
import DebugLogDrawer from '@/components/DebugLogDrawer';
import QuickSearch from '@/components/sidebar/QuickSearch';
import { dashboardItem, groupOfPath, isActivePath, navGroups, type NavGroup, type NavItem } from '@/components/sidebar/nav';
import { useTheme } from '@/hooks/useTheme';
import { setSidebarCollapsed, useSidebarCollapsed } from '@/lib/sidebarMode';

const OPEN_GROUPS_KEY = 'uwas-sidebar-groups';

function readOpenGroups(): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(OPEN_GROUPS_KEY) || '[]');
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [];
  } catch {
    return [];
  }
}

function rememberGroup(label: string, open: boolean) {
  const rest = readOpenGroups().filter(l => l !== label);
  try {
    localStorage.setItem(OPEN_GROUPS_KEY, JSON.stringify(open ? [...rest, label] : rest));
  } catch {
    // Preference storage may be blocked; the group still opens on this page.
  }
}

// Shared look of every row. The state colour is a tint of the brand colour
// under normal text: a white-label colour can be anything, so text in that
// colour could be unreadable.
const focusRing = 'outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-foreground/70';
const row = `flex items-center gap-3 rounded-md px-3 text-sm font-medium transition-colors ${focusRing}`;
const idle = 'text-sidebar-foreground hover:bg-accent/60 hover:text-foreground';
const railButton = `flex h-10 w-10 items-center justify-center rounded-md transition-colors ${focusRing}`;

function NavRow({ item, features, onClick }: { item: NavItem; features: FeaturesMap; onClick?: () => void }) {
  const { to, label, icon: Icon, featureKey } = item;
  const status = featureKey ? features[featureKey] : undefined;
  const off = status?.enabled === false;
  return (
    <NavLink
      to={to}
      end={to === '/'}
      onClick={onClick}
      title={off ? `${label}: feature not enabled${status?.reason ? ` (${status.reason})` : ''}` : undefined}
      className={({ isActive }) =>
        `${row} relative min-h-11 lg:min-h-8 ${
          isActive
            ? 'bg-primary/20 text-foreground before:absolute before:inset-y-1.5 before:left-0 before:w-[3px] before:rounded-full before:bg-primary'
            : idle
        }`
      }
    >
      <Icon size={16} className={`shrink-0 ${off ? 'opacity-50' : ''}`} />
      <span className="min-w-0 flex-1 truncate">{label}</span>
      {off && <span className="rounded border border-border px-1 text-[10px] leading-4">off</span>}
    </NavLink>
  );
}

function GroupSection({ group, open, current, onToggle, features, onNavigate }: {
  group: NavGroup;
  open: boolean;
  /** The page on screen belongs to this group. */
  current: boolean;
  onToggle: () => void;
  features: FeaturesMap;
  onNavigate: () => void;
}) {
  const Icon = group.icon;
  const id = `sidebar-group-${group.label.toLowerCase().replace(/[^a-z]+/g, '-')}`;
  return (
    <div>
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        className={`${row} min-h-11 w-full lg:min-h-9 ${current ? 'text-foreground hover:bg-accent/60' : idle}`}
      >
        <Icon size={16} className="shrink-0" />
        <span className="flex-1 text-left">{group.label}</span>
        {/* A closed group still says that the current page is inside it. */}
        {current && !open && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
        <ChevronRight size={14} className={`shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
      </button>
      {open && (
        <div id={id} className="mb-2 ml-[19px] flex flex-col gap-0.5 border-l border-border pl-2">
          {group.items.map(item => (
            <NavRow key={item.to} item={item} features={features} onClick={onNavigate} />
          ))}
        </div>
      )}
    </div>
  );
}

/** One group on the icon rail: its pages open in a panel beside the rail. */
function RailGroup({ group, current, features }: { group: NavGroup; current: boolean; features: FeaturesMap }) {
  const [top, setTop] = useState<number | null>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const closeTimer = useRef<number | undefined>(undefined);
  const focusPanel = useRef(false);
  const open = top !== null;
  const Icon = group.icon;

  const show = () => {
    window.clearTimeout(closeTimer.current);
    const wanted = buttonRef.current?.getBoundingClientRect().top ?? 0;
    const height = group.items.length * 34 + 56;
    setTop(Math.max(8, Math.min(wanted, window.innerHeight - height - 8)));
  };
  const hide = () => {
    window.clearTimeout(closeTimer.current);
    setTop(null);
  };
  // The pointer needs a moment to travel from the icon to the panel.
  const hideSoon = () => {
    window.clearTimeout(closeTimer.current);
    closeTimer.current = window.setTimeout(() => setTop(null), 150);
  };

  useEffect(() => () => window.clearTimeout(closeTimer.current), []);
  useEffect(() => {
    if (open && focusPanel.current) panelRef.current?.querySelector('a')?.focus();
    focusPanel.current = false;
  }, [open]);

  const onBlur = (e: React.FocusEvent) => {
    const next = e.relatedTarget as Node | null;
    if (next && !panelRef.current?.contains(next) && !buttonRef.current?.contains(next)) hide();
  };

  return (
    <div
      onPointerEnter={e => { if (e.pointerType === 'mouse') show(); }}
      onPointerLeave={e => { if (e.pointerType === 'mouse') hideSoon(); }}
      onBlur={onBlur}
      onKeyDown={e => {
        if (e.key !== 'Escape' || !open) return;
        e.stopPropagation();
        hide();
        buttonRef.current?.focus();
      }}
    >
      <button
        ref={buttonRef}
        type="button"
        aria-label={group.label}
        aria-expanded={open}
        onClick={e => {
          // detail is 0 when the click came from the keyboard.
          if (e.detail === 0) {
            if (open) panelRef.current?.querySelector('a')?.focus();
            else focusPanel.current = true;
          }
          show();
        }}
        className={`${railButton} ${current ? 'bg-primary/20 text-foreground' : open ? 'bg-accent/60 text-foreground' : idle}`}
      >
        <Icon size={18} />
      </button>
      {/* Portalled: the scrolling, transformed sidebar would clip it. */}
      {open && createPortal(
        <div ref={panelRef} className="fixed left-14 z-40 pl-3" style={{ top }}>
          <div
            role="group"
            aria-label={group.label}
            className="flex max-h-[calc(100vh-1rem)] w-56 flex-col gap-0.5 overflow-y-auto rounded-lg border border-border bg-card p-2 shadow-2xl"
          >
            <p className="px-3 py-1.5 text-xs font-semibold text-sidebar-foreground">{group.label}</p>
            {group.items.map(item => (
              <NavRow key={item.to} item={item} features={features} onClick={hide} />
            ))}
          </div>
        </div>,
        document.body,
      )}
    </div>
  );
}

export default function Sidebar() {
  const [mobileOpen, setMobileOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [version, setVersion] = useState('');
  const [branding, setBranding] = useState<BrandingConfig>({});
  const [features, setFeatures] = useState<FeaturesMap>({});
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const { theme, toggle } = useTheme();
  const collapsed = useSidebarCollapsed();
  const navRef = useRef<HTMLElement>(null);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
  const closeButtonRef = useRef<HTMLButtonElement>(null);

  const currentGroup = groupOfPath(pathname);
  const [openGroups, setOpenGroups] = useState<string[]>(() => [...readOpenGroups(), ...(currentGroup ? [currentGroup] : [])]);
  // Entering a group opens it, however the page was reached. The others stay
  // as they are, so rows do not move under the pointer.
  const [seenGroup, setSeenGroup] = useState(currentGroup);
  if (seenGroup !== currentGroup) {
    setSeenGroup(currentGroup);
    if (currentGroup && !openGroups.includes(currentGroup)) setOpenGroups([...openGroups, currentGroup]);
  }

  useEffect(() => {
    fetchSystem().then(s => setVersion(s?.version || '')).catch(() => {});
    fetchBranding().then(setBranding).catch(() => {});
    fetchFeatures().then(setFeatures).catch(() => {});
  }, []);

  // The stats bar and the debug log line up with the sidebar through
  // --sidebar-width, which this class switches (see index.css).
  useLayoutEffect(() => {
    document.documentElement.classList.toggle('sidebar-rail', collapsed);
    return () => document.documentElement.classList.remove('sidebar-rail');
  }, [collapsed]);

  useEffect(() => {
    navRef.current?.querySelector('[aria-current="page"]')?.scrollIntoView?.({ block: 'nearest' });
  }, [pathname, collapsed]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || e.key.toLowerCase() !== 'k') return;
      // Ctrl+K cuts a line in the terminal and in editors, and an open dialog
      // must keep the focus.
      const t = e.target;
      if (t instanceof HTMLElement && (t.isContentEditable || t.closest('input, textarea, select'))) return;
      if (document.querySelector('[role="dialog"], [role="alertdialog"]')) return;
      e.preventDefault();
      setSearchOpen(true);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  useEffect(() => {
    if (mobileOpen) closeButtonRef.current?.focus();
  }, [mobileOpen]);

  const toggleGroup = (label: string) => {
    const open = !openGroups.includes(label);
    setOpenGroups(open ? [...openGroups, label] : openGroups.filter(l => l !== label));
    rememberGroup(label, open);
  };

  const handleLogout = () => {
    // Revoke the session server-side, then redirect regardless of outcome.
    logout().finally(() => navigate('/login'));
  };

  const closeMobile = () => setMobileOpen(false);

  const name = branding.name || 'UWAS';
  const themeLabel = theme === 'dark' ? 'Light Mode' : 'Dark Mode';
  const ThemeIcon = theme === 'dark' ? Sun : Moon;
  const footerButton = collapsed
    ? `${railButton} ${idle}`
    : `flex min-h-11 flex-1 items-center gap-2 rounded-md px-3 text-xs font-medium transition-colors lg:min-h-9 ${focusRing} ${idle}`;
  const collapseButton = (
    <button
      type="button"
      onClick={() => setSidebarCollapsed(!collapsed)}
      aria-label={collapsed ? 'Expand menu' : 'Collapse menu'}
      title={collapsed ? 'Expand menu' : 'Collapse menu'}
      className={`${railButton} ${idle} max-lg:hidden ${collapsed ? '' : 'h-8! w-8!'}`}
    >
      {collapsed ? <PanelLeftOpen size={18} /> : <PanelLeftClose size={16} />}
    </button>
  );

  return (
    <>
      <button
        ref={menuButtonRef}
        type="button"
        onClick={() => setMobileOpen(!mobileOpen)}
        className={`fixed left-0 top-0 z-[31] flex h-11 w-12 items-center justify-center text-foreground lg:hidden ${focusRing}`}
        aria-label="Toggle menu"
        aria-expanded={mobileOpen}
      >
        <Menu size={20} />
      </button>

      {mobileOpen && <div className="fixed inset-0 z-[35] bg-black/50 lg:hidden" onClick={closeMobile} />}

      <aside
        onKeyDown={e => {
          if (e.key !== 'Escape' || !mobileOpen) return;
          closeMobile();
          menuButtonRef.current?.focus();
        }}
        className={`fixed left-0 top-0 z-40 flex h-full w-72 max-w-[85vw] shrink-0 flex-col border-r border-border bg-sidebar duration-200 motion-reduce:transition-none lg:static lg:visible lg:w-(--sidebar-width) lg:translate-x-0 ${
          mobileOpen
            ? 'translate-x-0 transition-transform' // visible at once, so it can take the focus
            : '-translate-x-full transition-[transform,visibility] max-lg:invisible'
        }`}
      >
        <div className={`flex items-center border-b border-border ${collapsed ? 'flex-col gap-1 px-3 py-3' : 'h-16 gap-3 px-4'}`}>
          {branding.logo_url ? (
            <img src={branding.logo_url} alt={name} className={collapsed ? 'max-h-8 max-w-10 object-contain' : 'h-8 max-w-28 object-contain'} />
          ) : (
            <div
              className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-sm font-bold text-white"
              style={{ backgroundColor: branding.primary_color || '#2563eb' }}
            >
              {name[0]}
            </div>
          )}
          {!collapsed && (
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm font-semibold leading-5 text-foreground">{name}</p>
              <p className="truncate font-mono text-[11px] leading-4 text-sidebar-foreground">{version || '...'}</p>
            </div>
          )}
          {collapseButton}
          <button
            ref={closeButtonRef}
            type="button"
            onClick={() => { closeMobile(); menuButtonRef.current?.focus(); }}
            aria-label="Close menu"
            className={`${railButton} ${idle} -mr-2 lg:hidden`}
          >
            <X size={18} />
          </button>
        </div>

        <div className={collapsed ? 'flex justify-center pt-3' : 'px-3 pt-3'}>
          <button
            type="button"
            onClick={() => setSearchOpen(true)}
            aria-label="Quick search"
            aria-keyshortcuts="Control+K Meta+K"
            title={collapsed ? 'Quick search (Ctrl+K)' : undefined}
            className={collapsed
              ? `${railButton} ${idle}`
              : `flex min-h-11 w-full items-center gap-3 rounded-md border border-border bg-background/60 px-3 text-sm text-sidebar-foreground transition-colors hover:text-foreground lg:min-h-9 ${focusRing}`}
          >
            <Search size={collapsed ? 18 : 15} className="shrink-0" />
            {!collapsed && (
              <>
                <span className="flex-1 text-left">Search…</span>
                <kbd className="rounded border border-border px-1.5 font-mono text-[10px] leading-4 max-lg:hidden">Ctrl K</kbd>
              </>
            )}
          </button>
        </div>

        {collapsed ? (
          <nav ref={navRef} aria-label="Main" className="flex flex-1 flex-col items-center gap-1 overflow-y-auto py-3">
            <NavLink
              to="/"
              end
              aria-label={dashboardItem.label}
              title={dashboardItem.label}
              className={({ isActive }) => `${railButton} shrink-0 ${isActive ? 'bg-primary/20 text-foreground' : idle}`}
            >
              <dashboardItem.icon size={18} />
            </NavLink>
            {navGroups.map(group => (
              <RailGroup key={group.label} group={group} current={group.label === currentGroup} features={features} />
            ))}
          </nav>
        ) : (
          <nav ref={navRef} aria-label="Main" className="flex flex-1 flex-col gap-0.5 overflow-y-auto px-3 py-3">
            <div className="lg:*:min-h-9!">
              <NavRow item={dashboardItem} features={features} onClick={closeMobile} />
            </div>
            {navGroups.map(group => (
              <GroupSection
                key={group.label}
                group={group}
                open={openGroups.includes(group.label)}
                current={group.items.some(i => isActivePath(pathname, i.to))}
                onToggle={() => toggleGroup(group.label)}
                features={features}
                onNavigate={closeMobile}
              />
            ))}
          </nav>
        )}

        <div className={`border-t border-border ${collapsed ? 'flex flex-col items-center gap-1 py-2' : 'px-3 py-2'}`}>
          <div className={collapsed ? 'contents' : 'flex gap-1'}>
            <button type="button" onClick={toggle} aria-label={collapsed ? themeLabel : undefined} title={collapsed ? themeLabel : undefined} className={footerButton}>
              <ThemeIcon size={collapsed ? 18 : 15} className="shrink-0" />
              {!collapsed && themeLabel}
            </button>
            <button type="button" onClick={handleLogout} aria-label={collapsed ? 'Logout' : undefined} title={collapsed ? 'Logout' : undefined} className={footerButton}>
              <LogOut size={collapsed ? 18 : 15} className="shrink-0" />
              {!collapsed && 'Logout'}
            </button>
          </div>
          <DebugLogDrawer compact={collapsed} />
          {/* branding.footer_text was editable in Settings and typed in the
              API client, but nothing ever rendered it. */}
          {branding.footer_text && !collapsed && (
            <p className="px-3 pb-1 pt-2 text-xs text-sidebar-foreground break-words">{branding.footer_text}</p>
          )}
        </div>
      </aside>

      {searchOpen && (
        <QuickSearch features={features} onClose={() => setSearchOpen(false)} onNavigate={closeMobile} />
      )}
    </>
  );
}
