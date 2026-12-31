import { afterEach, describe, expect, it, vi } from 'vitest';
import { applyBrandColor, brandShades, contrast, restoreBrandColor } from './brandColor';

const root = document.documentElement;
const get = (name: string) => root.style.getPropertyValue(name);

afterEach(() => {
  vi.restoreAllMocks();
  applyBrandColor('');
});

describe('brandShades', () => {
  const colors = ['#2563eb', '#ffffff', '#000000', '#ffd400', '#ff0000', '#16a34a', '#7c3aed', '#0ea5e9', '#777777', '#f0a', '#fef9c3', '#0b1026'];
  it.each(colors.flatMap(c => [[c, 'dark', '#1a1a1f'], [c, 'light', '#ffffff']] as const))(
    '%s is legible in the %s theme', (color, theme, card) => {
      const s = brandShades(color, theme);
      expect(contrast(s.on, s.fill)).toBeGreaterThanOrEqual(4.2);
      expect(contrast(s.on, s.hover)).toBeGreaterThanOrEqual(4.2);
      expect(contrast(s.text, card)).toBeGreaterThanOrEqual(4.5);
      expect(contrast(s.fill, card)).toBeGreaterThanOrEqual(1.55);
    });

  it('keeps a colour that is legible as it is', () => {
    expect(brandShades('#2563eb', 'dark')).toMatchObject({ fill: '#2563eb', on: '#ffffff' });
    expect(brandShades('#ffd400', 'dark')).toMatchObject({ fill: '#ffd400', on: '#131316', text: '#ffd400' });
  });
});

describe('applyBrandColor', () => {
  it('sets the shades of both themes and restores them on the next start', () => {
    applyBrandColor(' #16a34a ');
    expect(get('--brand-fill-dark')).toBe('#16a34a');
    expect(get('--brand-text-light')).not.toBe('');
    root.removeAttribute('style');
    restoreBrandColor();
    expect(get('--brand-fill-dark')).toBe('#16a34a');
  });

  it.each(['', undefined, 'red', '#12', 'url(https://example.com)', '#fff;}'])('returns to the default for %s', value => {
    applyBrandColor('#16a34a');
    applyBrandColor(value);
    expect(get('--brand-fill-dark')).toBe('');
    root.removeAttribute('style');
    restoreBrandColor();
    expect(get('--brand-fill-dark')).toBe('');
  });

  it('works when storage is blocked', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked'); });
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked'); });
    applyBrandColor('#16a34a');
    expect(get('--brand-fill-dark')).toBe('#16a34a');
    expect(() => restoreBrandColor()).not.toThrow();
  });
});
