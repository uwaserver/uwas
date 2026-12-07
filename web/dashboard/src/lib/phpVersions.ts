import type { PHPInstall } from '@/lib/api';

export interface PHPVersionOption { version: string; label: string }

/**
 * One assignable entry per PHP branch (#134). The server picks the engine
 * itself (the system php-fpm socket when it runs, else a UWAS-managed php-cgi
 * worker), so listing each binary offered an FPM/CGI choice the request never
 * carried.
 */
export function phpVersionOptions(installs: PHPInstall[]): PHPVersionOption[] {
  const byBranch = new Map<string, { version: string; fpm: boolean; cgi: boolean }>();
  for (const i of installs) {
    if (i.sapi === 'cli' || i.disabled) continue;
    const branch = i.version.split('.').slice(0, 2).join('.');
    const cur = byBranch.get(branch) ?? { version: i.version, fpm: false, cgi: false };
    if (i.sapi === 'fpm-fcgi') cur.fpm = true;
    else cur.cgi = true;
    byBranch.set(branch, cur);
  }
  return [...byBranch.entries()]
    .sort(([a], [b]) => b.localeCompare(a, undefined, { numeric: true }))
    .map(([branch, v]) => ({
      version: v.version,
      label: `PHP ${v.version} — ${v.fpm ? `system php${branch}-fpm when running${v.cgi ? ', else php-cgi' : ''}` : 'php-cgi (UWAS-managed)'}`,
    }));
}
