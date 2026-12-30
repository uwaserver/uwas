import { it, expect } from 'vitest';
import { isPubliclyRoutable } from './net';

it.each(['fe80::1', 'fe90::1', 'fea0::1', 'febf::1', 'FEA0::2'])('marks link-local %s unreachable for webhook delivery', host => {
 expect(isPubliclyRoutable(new URL('http://[' + host + ']/').hostname)).toBe(false);
});
it.each(['fe7f::1', 'fec0::1', '2001:4860:4860::8888'])('preserves classification outside link-local %s', host => {
 expect(isPubliclyRoutable(host)).toBe(true);
});
