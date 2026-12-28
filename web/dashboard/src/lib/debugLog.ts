export type DebugLogLevel = 'info' | 'success' | 'warn' | 'error';

export interface DebugLogEntry {
  id: number;
  time: string;
  level: DebugLogLevel;
  scope: string;
  message: string;
  detail?: string;
  duration_ms?: number;
}

type Listener = () => void;

const maxEntries = 500;
const storageKey = 'uwas_debug_log_enabled';

let entries: DebugLogEntry[] = [];
let enabled = readInitialEnabled();
let nextID = 1;
let snapshot = { enabled, entries };
const listeners = new Set<Listener>();

function readInitialEnabled() {
  try {
    return localStorage.getItem(storageKey) === 'true';
  } catch {
    return false;
  }
}

function emitChange() {
  snapshot = { enabled, entries };
  for (const listener of listeners) listener();
}

export function subscribeDebugLog(listener: Listener) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function getDebugLogSnapshot() {
  return snapshot;
}

export function setDebugLogEnabled(value: boolean) {
  enabled = value;
  try {
    localStorage.setItem(storageKey, value ? 'true' : 'false');
  } catch {
    // Debug logging remains usable for the current page even if storage is blocked.
  }
  emitChange();
}

export function clearDebugLog() {
  entries = [];
  emitChange();
}

export function addDebugLog(entry: Omit<DebugLogEntry, 'id' | 'time'>) {
  if (!enabled) return;
  entries = [
    {
      id: nextID++,
      time: new Date().toISOString(),
      ...entry,
    },
    ...entries,
  ].slice(0, maxEntries);
  emitChange();
}

export function formatDebugDetail(value: unknown): string | undefined {
  if (value === undefined || value === null || value === '') return undefined;
  const limit = 30000;
  const truncate = (s: string) => (s.length > limit ? `${s.slice(0, limit)}\n... truncated ${s.length - limit} chars` : s);
  if (typeof value === 'string') return truncate(redactDebugText(value));
  try {
    return truncate(redactDebugText(JSON.stringify(value, null, 2)));
  } catch {
    return truncate(redactDebugText(String(value)));
  }
}

export function redactDebugText(input: string): string {
  return input
    // The value ends at the first quote that is not escaped (F73435).
    .replace(/((?:authorization|x-pin-code|x-totp-code|password|token|secret|api_?key|(?:secret|access|purge)_key|access_key_id)"\s*:\s*")(?:[^"\\]|\\.)+/gi, '$1***')
    .replace(/((?:["_.-]pass|["_.-]pin|"code)"\s*:\s*")(?:[^"\\]|\\.)+/gi, '$1***')
    .replace(/(codes"\s*:\s*)\[[^\]]*\]/gi, '$1["***"]')
    .replace(/-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)/g, '***')
    .replace(/otpauth:\/\/[^"\s]+/gi, 'otpauth://***')
    .replace(/(Bearer\s+)[A-Za-z0-9._~+/=-]+/gi, '$1***')
    .replace(/(gh[pousr]_[A-Za-z0-9_]+)/g, 'gh*_***');
}
