// Duration helpers for the window <select>s on the Security and Domain pages.
//
// The server stores a window as a Go time.Duration and marshals it with
// Duration.String(), which is canonical: 1 minute is "1m0s", not "1m", and
// 5 minutes is "5m0s". A <select> whose option values were "1m"/"5m"/"15m"
// therefore never matched a stored minute value, so the browser fell back to
// rendering the FIRST option — the panel showed "10 seconds" while the domain
// was actually limited per minute. normalizeWindowValue maps whatever the API
// returns (canonical "1m0s", a legacy "1m", or a bare-second "60s") onto the
// option value the select actually carries, so the control reflects reality.

export const WINDOW_DEFAULT = '1m0s';

// Option values must equal Go's Duration.String() output so save → store →
// reload round-trips without drift.
export const WINDOW_OPTIONS: { value: string; seconds: number }[] = [
  { value: '10s', seconds: 10 },
  { value: '30s', seconds: 30 },
  { value: '1m0s', seconds: 60 },
  { value: '5m0s', seconds: 300 },
  { value: '15m0s', seconds: 900 },
];

// parseDurationSeconds parses a simple Go-style duration ("10s", "1m", "1m0s",
// "1h30m") into seconds, preserving fractional units, or null if it is not a duration.
//
// Accepts a number too: the API marshals a zero Duration as the JSON number 0
// (and could return a positive number as seconds), so a caller passing the raw
// field must not blow up on `(0).trim()`. A number <= 0 means "unset".
const SECOND = 1_000_000_000n;
const durationUnits: Record<string, bigint> = {
  ns: 1n, us: 1_000n, 'µs': 1_000n, 'μs': 1_000n, ms: 1_000_000n,
  s: SECOND, m: 60n * SECOND, h: 3600n * SECOND,
};

// Parse the exact API value before converting to display units.
function durationNanos(v: string | number | undefined | null): bigint | null {
  if (typeof v === 'number') {
    return Number.isFinite(v * 1e9) && v > 0 ? BigInt(Math.round(v * 1e9)) : null;
  }
  const text = (v ?? '').trim().replace(/^\+/, '');
  if (text === '0') return 0n;
  const re = /(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/g;
  let value = 0n;
  let end = 0;
  for (const match of text.matchAll(re)) {
    if (match.index !== end) return null;
    const [whole, fraction = ''] = match[1].split('.');
    const unit = durationUnits[match[2]];
    value += BigInt(whole || '0') * unit;
    if (fraction) value += BigInt(fraction) * unit / 10n ** BigInt(fraction.length);
    end += match[0].length;
  }
  return end > 0 && end === text.length ? value : null;
}

export function parseDurationSeconds(v: string | number | undefined | null): number | null {
  const nanos = durationNanos(v);
  return nanos === null ? null : Number(nanos) / 1e9;
}

// normalizeWindowValue maps any stored window onto a canonical option value.
// An unknown-but-valid duration is returned in canonical form so it still
// round-trips even if it is not one of the presets; anything unparseable falls
// back to the default.
export function normalizeWindowValue(v: string | number | undefined | null): string {
  const nanos = durationNanos(v);
  if (nanos === null) return WINDOW_DEFAULT;
  const preset = WINDOW_OPTIONS.find((o) => BigInt(o.seconds) * SECOND === nanos);
  return preset?.value ?? canonicalNanos(nanos);
}

// canonicalDuration renders seconds the way Go's Duration.String() does,
// so a non-preset value the operator set via YAML still matches on reload.
function decimalUnit(value: bigint, unit: bigint, digits: number): string {
  const fraction = (value % unit).toString().padStart(digits, '0').replace(/0+$/, '');
  return (value / unit).toString() + (fraction ? '.' + fraction : '');
}

function canonicalNanos(nanos: bigint): string {
  if (nanos <= 0n) return '0s';
  if (nanos < SECOND) {
    if (nanos >= 1_000_000n) return decimalUnit(nanos, 1_000_000n, 6) + 'ms';
    if (nanos >= 1_000n) return decimalUnit(nanos, 1_000n, 3) + 'µs';
    return nanos.toString() + 'ns';
  }
  const hours = nanos / (3600n * SECOND);
  const minutes = nanos / (60n * SECOND) % 60n;
  let out = hours > 0n ? hours.toString() + 'h' : '';
  if (hours > 0n || minutes > 0n) out += minutes.toString() + 'm';
  return out + decimalUnit(nanos % (60n * SECOND), SECOND, 9) + 's';
}

export function canonicalDuration(totalSeconds: number): string {
  if (!Number.isFinite(totalSeconds) || totalSeconds <= 0) return '0s';
  return canonicalNanos(BigInt(Math.round(totalSeconds * 1e9)));
}
