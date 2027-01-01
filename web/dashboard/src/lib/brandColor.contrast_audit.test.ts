import { expect, it } from 'vitest';
import { brandShades, contrast } from './brandColor';

// F73914: the better of ink and white may still fail normal-text contrast.
it('keeps accepted grey brand button text legible', () => {
  const control = brandShades('#2563eb', 'dark');
  expect(contrast(control.on, control.fill)).toBeGreaterThanOrEqual(4.5);

  const shades = brandShades('#777777', 'dark');
  expect(contrast(shades.on, shades.fill)).toBeGreaterThanOrEqual(4.5);
});
