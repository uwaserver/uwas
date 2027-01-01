// The brand colour from Settings (global.admin.branding.primary_color) can be
// any colour, but white text on yellow or a black link on the dark theme cannot
// be read. The shades below are derived from it so that every one is legible;
// index.css reads them and falls back to the panel's blue.
type RGB = [number, number, number];

const STORAGE_KEY = 'uwas-brand-color';
const HEX = /^#(?:[0-9a-f]{3}|[0-9a-f]{6})$/i;
const WHITE: RGB = [255, 255, 255];
const BLACK: RGB = [0, 0, 0];
const INK = '#131316';

// Card colour of each theme (index.css), and the way out when a shade is too
// close to it.
const THEMES = {
  dark: { card: [0x1a, 0x1a, 0x1f] as RGB, away: WHITE },
  light: { card: WHITE, away: BLACK },
};

function parse(hex: string): RGB {
  const h = hex.length === 4 ? hex.slice(1).replace(/./g, '$&$&') : hex.slice(1);
  return [0, 2, 4].map(i => parseInt(h.slice(i, i + 2), 16)) as RGB;
}
const format = (c: RGB) => '#' + c.map(v => Math.round(v).toString(16).padStart(2, '0')).join('');
const mix = (a: RGB, b: RGB, share: number) => a.map((v, i) => v + (b[i] - v) * share) as RGB;

function luminance(c: RGB): number {
  const [r, g, b] = c.map(v => {
    const s = v / 255;
    return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function ratio(a: RGB, b: RGB): number {
  const [x, y] = [luminance(a), luminance(b)];
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

/** WCAG contrast ratio of two hex colours. */
export const contrast = (a: string, b: string) => ratio(parse(a), parse(b));

/** Moves a colour away from the card until it passes. */
function shift(color: RGB, away: RGB, ok: (c: RGB) => boolean): RGB {
  for (let share = 0; share < 1; share += 0.04) {
    const c = mix(color, away, share);
    if (ok(c)) return c;
  }
  return away;
}

export interface BrandShades {
  fill: string;   // buttons, switches
  hover: string;
  on: string;     // text on the fill
  text: string;   // links, icons, focus and selection borders
}

export function brandShades(hex: string, theme: 'dark' | 'light'): BrandShades {
  const { card, away } = THEMES[theme];
  const color = parse(hex);
  let fill = shift(color, away, c => ratio(c, card) >= 1.6);
  const ink = parse(INK);
  const visibleFill = parse(format(fill));
  const onWhite = ratio(visibleFill, WHITE);
  const white = onWhite >= 4.5 || onWhite >= ratio(visibleFill, ink);
  const foreground = white ? WHITE : ink;
  // Midtones can fail with both palette foregrounds. Move the derived fill
  // slightly, checking the rounded colour that CSS will actually receive.
  if (ratio(visibleFill, foreground) < 4.5) {
    fill = shift(fill, white ? BLACK : WHITE, c => ratio(parse(format(c)), foreground) >= 4.5);
  }
  return {
    fill: format(fill),
    hover: format(mix(fill, white ? BLACK : WHITE, 0.15)),
    on: white ? '#ffffff' : INK,
    // Selected rows put this text on a 20% tint of itself.
    text: format(shift(color, away, c => ratio(c, mix(card, c, 0.2)) >= 4.5)),
  };
}

/** Applies the brand colour to the panel. Anything but a hex colour, also an
 *  empty value, brings the default back: the value comes from the config and
 *  must not reach CSS unchecked. */
export function applyBrandColor(value: string | null | undefined): void {
  const hex = value?.trim() ?? '';
  const valid = HEX.test(hex);
  const { style } = document.documentElement;
  for (const theme of ['dark', 'light'] as const) {
    const shades = valid ? brandShades(hex, theme) : null;
    for (const name of ['fill', 'hover', 'on', 'text'] as const) {
      if (shades) style.setProperty(`--brand-${name}-${theme}`, shades[name]);
      else style.removeProperty(`--brand-${name}-${theme}`);
    }
  }
  try {
    if (valid) localStorage.setItem(STORAGE_KEY, hex);
    else localStorage.removeItem(STORAGE_KEY);
  } catch { /* storage blocked: the colour arrives with the first request */ }
}

/** The colour of the last visit, so that the panel does not start in blue. */
export function restoreBrandColor(): void {
  try {
    applyBrandColor(localStorage.getItem(STORAGE_KEY));
  } catch { /* storage blocked */ }
}
