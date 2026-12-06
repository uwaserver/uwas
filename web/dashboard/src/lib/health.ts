import type { DomainHealth } from './api';

// One vocabulary for a domain's health probe, shared by the Dashboard and the
// Domains page, which used to print "up/error/down" and "Active/DOWN/Inactive"
// for the same sites (#169).
//   up    — answered with 2xx/3xx
//   error — answered, but with 4xx/5xx (code shown)
//   down  — no answer (connection failed, blocked or timed out)
export type HealthWord = 'Up' | 'Error' | 'Down';

export function healthWord(h: Pick<DomainHealth, 'status'>): HealthWord {
  if (h.status === 'up') return 'Up';
  if (h.status === 'error') return 'Error';
  return 'Down';
}

export function healthTitle(h: Pick<DomainHealth, 'status' | 'code' | 'ms' | 'error' | 'note'>): string {
  const word = healthWord(h);
  // note: how the check ran when not by name (e.g. on the local listener
  // because the name resolves to this machine).
  const note = h.note ? ` — ${h.note}` : '';
  if (word === 'Up') return `Up: HTTP ${h.code} in ${h.ms}ms${note}`;
  if (word === 'Error') return `Error: answered HTTP ${h.code}${h.error ? ` (${h.error})` : ''}${note}`;
  return `Down: ${h.error || 'no answer'}${note}`;
}
