import type { ComponentType } from 'react';
import {
  Activity, AppWindow, Archive, ArrowRightLeft, Box, BrickWall, ChartColumn, ClipboardList, Clock, Cloud, Copy,
  Database, EthernetPort, FileCode, FileCog, FolderOpen, Gauge, Globe, Info, Layers, LayoutDashboard, LibraryBig,
  Lock, Mail, MonitorCog, Network, Newspaper, Package, RefreshCw, ScrollText, Server, Settings, Shield,
  ShieldCheck, ShieldQuestionMark, SlidersHorizontal, Stethoscope, Table2, Terminal, TrendingUp, UserCog,
  Users, WandSparkles, Waypoints, Webhook, Zap,
} from 'lucide-react';

export type NavIcon = ComponentType<{ size?: number; className?: string }>;

export interface NavItem {
  to: string;
  label: string;
  icon: NavIcon;
  /** Other words an operator may type in the quick search for this page. */
  keywords?: string;
  /**
   * Optional feature key from /api/v1/features. When the feature is reported
   * as disabled, the menu item is marked "off" and shows the reason, but stays
   * clickable so the user can still see the page (which renders a
   * FeatureBanner explaining the same thing).
   */
  featureKey?: string;
}

export interface NavGroup {
  label: string;
  icon: NavIcon;
  items: NavItem[];
}

export const dashboardItem: NavItem = {
  to: '/', label: 'Dashboard', icon: LayoutDashboard, keywords: 'home overview requests',
};

export const navGroups: NavGroup[] = [
  {
    label: 'Sites',
    icon: Globe,
    items: [
      { to: '/domains', label: 'Domains', icon: AppWindow, keywords: 'sites hosts vhost aliases proxy' },
      { to: '/topology', label: 'Topology', icon: Network, keywords: 'map graph upstreams' },
      { to: '/certificates', label: 'Certificates', icon: Lock, keywords: 'ssl tls https acme letsencrypt' },
      { to: '/dns', label: 'DNS', icon: Waypoints, keywords: 'records zone nameserver mx txt cname' },
      { to: '/cloudflare', label: 'Cloudflare', icon: Cloud, keywords: 'tunnel cdn zones' },
      { to: '/wordpress', label: 'WordPress', icon: Newspaper, keywords: 'wp plugins themes blog' },
      { to: '/clone', label: 'Clone / Staging', icon: Copy, keywords: 'duplicate copy test site' },
      { to: '/migrate', label: 'Migration', icon: ArrowRightLeft, keywords: 'import nginx apache cpanel move ssh' },
      { to: '/file-manager', label: 'File Manager', icon: FolderOpen, keywords: 'files upload edit browse' },
    ],
  },
  {
    label: 'Apps & Data',
    icon: Layers,
    items: [
      { to: '/php', label: 'PHP', icon: FileCode, keywords: 'fpm versions extensions install' },
      { to: '/php-config', label: 'PHP Config', icon: SlidersHorizontal, keywords: 'php.ini memory limit upload size' },
      { to: '/apps', label: 'Applications', icon: Box, featureKey: 'apps', keywords: 'node python deploy git docker process' },
      { to: '/software', label: 'Software Library', icon: LibraryBig, keywords: 'install docker containers catalog' },
      { to: '/database', label: 'Database', icon: Database, keywords: 'mysql mariadb users export import' },
      { to: '/db-explorer', label: 'DB Explorer', icon: Table2, keywords: 'sql query tables rows' },
    ],
  },
  {
    label: 'Server',
    icon: Server,
    items: [
      { to: '/users', label: 'SFTP Users', icon: Users, keywords: 'ftp accounts ssh keys' },
      { to: '/cron', label: 'Cron Jobs', icon: Clock, featureKey: 'cron_monitor', keywords: 'schedule tasks timer' },
      { to: '/services', label: 'Services', icon: Activity, keywords: 'systemd restart start stop' },
      { to: '/packages', label: 'Packages', icon: Package, keywords: 'apt dnf install system' },
      { to: '/ip-management', label: 'IP Management', icon: EthernetPort, keywords: 'address ipv4 ipv6 network' },
      { to: '/email', label: 'Email Guide', icon: Mail, keywords: 'mail spf dkim dmarc smtp' },
    ],
  },
  {
    label: 'Performance',
    icon: ChartColumn,
    items: [
      { to: '/cache', label: 'Cache', icon: Zap, keywords: 'purge redis esi hit ratio' },
      { to: '/metrics', label: 'Metrics', icon: Gauge, keywords: 'prometheus latency p99' },
      { to: '/analytics', label: 'Analytics', icon: TrendingUp, keywords: 'traffic visitors bandwidth' },
      { to: '/logs', label: 'Logs', icon: ScrollText, keywords: 'access errors requests' },
    ],
  },
  {
    label: 'Security',
    icon: Shield,
    items: [
      { to: '/security', label: 'Security', icon: ShieldCheck, featureKey: 'security_stats', keywords: 'waf blocked bots rate limit' },
      { to: '/firewall', label: 'Firewall', icon: BrickWall, keywords: 'ufw ports allow deny' },
      { to: '/unknown-domains', label: 'Unknown Domains', icon: ShieldQuestionMark, featureKey: 'unknown_domains', keywords: 'unconfigured hosts' },
      { to: '/audit', label: 'Audit Log', icon: ClipboardList, keywords: 'history changes who' },
      { to: '/admin-users', label: 'Admin Users', icon: UserCog, keywords: 'accounts roles reseller password 2fa' },
    ],
  },
  {
    label: 'System',
    icon: MonitorCog,
    items: [
      { to: '/setup', label: 'Setup Wizard', icon: WandSparkles, keywords: 'install first start' },
      { to: '/config-editor', label: 'Config Editor', icon: FileCog, keywords: 'yaml uwas.yaml raw' },
      { to: '/webhooks', label: 'Webhooks', icon: Webhook, featureKey: 'webhooks', keywords: 'events notify' },
      { to: '/backups', label: 'Backups', icon: Archive, featureKey: 'backups', keywords: 'restore s3 snapshot archive' },
      { to: '/terminal', label: 'Terminal', icon: Terminal, keywords: 'shell console bash' },
      { to: '/updates', label: 'Updates', icon: RefreshCw, keywords: 'upgrade version release' },
      { to: '/doctor', label: 'Doctor', icon: Stethoscope, keywords: 'diagnose fix health check' },
      { to: '/settings', label: 'Settings', icon: Settings, keywords: 'options branding notifications 2fa api key' },
      { to: '/about', label: 'About', icon: Info, keywords: 'version license' },
    ],
  },
];

/** True on the page itself and below it: /domains/x is Domains, /php-config is not PHP. */
export function isActivePath(pathname: string, to: string): boolean {
  return pathname === to || (to !== '/' && pathname.startsWith(`${to}/`));
}

export function groupOfPath(pathname: string): string | undefined {
  return navGroups.find(g => g.items.some(i => isActivePath(pathname, i.to)))?.label;
}

export interface NavMatch {
  to: string;
  label: string;
  icon: NavIcon;
  /** Where the page sits in the menu, or what kind of entry it is. */
  hint: string;
  featureKey?: string;
}

const allPages: (NavMatch & { keywords: string })[] = [
  { ...dashboardItem, keywords: dashboardItem.keywords ?? '', hint: 'Overview' },
  ...navGroups.flatMap(g => g.items.map(i => ({ ...i, keywords: i.keywords ?? '', hint: g.label }))),
];

/** Lower is better; undefined when a typed word is found nowhere. */
function rank(page: (typeof allPages)[number], words: string[]): number | undefined {
  const label = page.label.toLowerCase();
  const labelWords = label.split(/[^a-z0-9]+/);
  const others = `${page.keywords} ${page.hint}`.toLowerCase().split(' ');
  let total = 0;
  for (const w of words) {
    if (label.startsWith(w)) total += 0;
    else if (labelWords.some(l => l.startsWith(w))) total += 1;
    else if (label.includes(w)) total += 2;
    else if (others.some(o => o.startsWith(w))) total += 3;
    else return undefined;
  }
  return total;
}

const MAX_HOSTS = 6;

/** Pages, then configured sites, that match every typed word. */
export function searchNav(query: string, hosts: string[] = []): NavMatch[] {
  const words = query.toLowerCase().trim().split(/\s+/).filter(Boolean);
  if (!words.length) return allPages;
  const pages = allPages
    .map(page => ({ page, score: rank(page, words) }))
    .filter((r): r is { page: (typeof allPages)[number]; score: number } => r.score !== undefined)
    .sort((a, b) => a.score - b.score)
    .map(r => r.page);
  const sites = hosts
    .filter(h => words.every(w => h.toLowerCase().includes(w)))
    .slice(0, MAX_HOSTS)
    .map(h => ({ to: `/domains/${encodeURIComponent(h)}`, label: h, icon: Globe, hint: 'Site' }));
  return [...pages, ...sites];
}
