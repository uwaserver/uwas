import { describe, it, expect } from 'vitest';
import { phpVersionOptions } from './phpVersions';
import type { PHPInstall } from './api';

// #134: one option per branch, each with a distinct value.
describe('phpVersionOptions', () => {
  it('collapses engines of a branch into one option', () => {
    const mk = (version: string, sapi: string, binary: string) => ({ version, sapi, binary, config_file: '', extensions: [], disabled: false }) as unknown as PHPInstall;
    const opts = phpVersionOptions([
      mk('8.5.12', 'cgi-fcgi', '/usr/bin/php-cgi'),
      mk('8.4.27', 'cgi-fcgi', '/usr/bin/php-cgi8.4'),
      mk('8.4.27', 'fpm-fcgi', '/usr/sbin/php-fpm8.4'),
      mk('8.5.12', 'fpm-fcgi', '/usr/sbin/php-fpm8.5'),
      mk('8.5.12', 'cli', '/usr/bin/php8.5'),
    ]);
    expect(opts.map(o => o.version)).toEqual(['8.5.12', '8.4.27']);
    expect(new Set(opts.map(o => o.version)).size).toBe(opts.length);
    expect(opts[0].label).toContain('php8.5-fpm');
  });
});
