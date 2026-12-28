import { expect, it } from 'vitest';
import { formatDebugDetail, redactDebugText } from './debugLog';

// F73435: the debug log has a Copy button, and these values went into it as
// they were: request and response bodies of the panel's own calls.

it.each([
  ['new API key', '{"api_key":"S3CRET"}'],
  ['settings save', '{"global.admin.api_key":"S3CRET","global.backup.s3.secret_key":"S3CRET"}'],
  ['S3 access keys', '{"global.acme.dns_credentials.access_key_id":"S3CRET","global.acme.dns_credentials.secret_access_key":"S3CRET"}'],
  ['OAuth secret', '{"global.admin.oauth.github_client_secret":"S3CRET"}'],
  ['cache purge key', '{"global.cache.purge_key":"S3CRET"}'],
  ['webhook secret', '{"webhook_secret":"S3CRET"}'],
  ['PIN change', '{"pin":"S3CRET","new_pin":"S3CRET"}'],
  ['2FA setup', '{"secret":"S3CRET","uri":"otpauth://totp/UWAS:admin?secret=S3CRET&issuer=UWAS"}'],
  ['2FA code', '{"code":"S3CRET"}'],
  ['recovery codes', '{"codes":["S3CRET","S3CRET"],"count":2}'],
  ['database password', '{"db_pass":"S3CRET","ssh_pass":"S3CRET"}'],
  ['certificate key', '{"key":"-----BEGIN PRIVATE KEY-----\\nS3CRET\\n-----END PRIVATE KEY-----\\n"}'],
  ['password with a quote in it', '{"password":"ab\\"S3CRET"}'],
  ['control: password', '{"password":"S3CRET"}'],
  ['control: bearer', 'Authorization: Bearer S3CRET'],
])('%s is masked', (_name, text) => {
  expect(redactDebugText(text)).not.toContain('S3CRET');
  expect(formatDebugDetail(text)).toContain('***');
});

it('control: ordinary fields stay readable and the JSON stays valid', () => {
  const body = { key: 'memory_limit', value: '256M', host: 'a.example', mapping: 'x', status_code: 200, token_mask: 'abcd', password: 'a"b', ok: true };
  expect(JSON.parse(redactDebugText(JSON.stringify(body)))).toEqual({ ...body, password: '***' });
});
