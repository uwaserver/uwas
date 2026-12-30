import { it, expect } from 'vitest';
import { normalizeWindowValue } from './duration';
it('keeps API subsecond windows when editing and saving', () => {
 expect(normalizeWindowValue('60s')).toBe('1m0s');
 expect(normalizeWindowValue('500ms')).toBe('500ms');
});
it('keeps API precision and formats smaller units', () => {
 expect(normalizeWindowValue('1m0.000000001s')).toBe('1m0.000000001s');
 expect(normalizeWindowValue('1500ns')).toBe('1.5µs');
 expect(normalizeWindowValue('1.5s')).toBe('1.5s');
});
