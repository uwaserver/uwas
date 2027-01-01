import { describe, expect, it } from 'vitest';
import { pluginStatusText, wpHardenAllOptions } from '@/lib/api';

describe('wpHardenAllOptions', () => {
  it('forces HTTPS for wp-admin only on a site with SSL', () => {
    expect(wpHardenAllOptions({ site_url: 'https://a.example' })).toHaveProperty('force_ssl_admin', true);
    const plain = wpHardenAllOptions({ site_url: 'http://a.example' });
    expect(plain).not.toHaveProperty('force_ssl_admin');
    expect(plain).toMatchObject({ disable_xmlrpc: true, disable_file_edit: true, block_dir_listing: true });
  });
});

describe('pluginStatusText', () => {
  it('names the states that have no switch', () => {
    expect(pluginStatusText('must-use')).toBe('Always on');
    expect(pluginStatusText('unknown')).toMatch(/WP-CLI/);
  });
});
