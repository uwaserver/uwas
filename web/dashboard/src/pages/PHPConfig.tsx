import { useState, useEffect, useRef } from 'react';
import { Link as RouterLink } from 'react-router';
import { Save, RefreshCw, CheckCircle, RotateCw, XCircle, FileCode } from 'lucide-react';
import {
  fetchPHP, fetchPHPConfig, updatePHPConfigKey, fetchPHPConfigRaw, savePHPConfigRaw,
  restartPHP,
} from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';

const popularSettings = [
  { key: 'memory_limit', label: 'Memory Limit', placeholder: '256M', hint: 'Max memory per PHP process (-1 = unlimited)', validate: /^(-1|\d+[KMG]?)$/i },
  { key: 'max_execution_time', label: 'Max Execution Time', placeholder: '300', hint: 'Seconds (0 = unlimited)', validate: /^\d+$/ },
  { key: 'upload_max_filesize', label: 'Upload Max Size', placeholder: '64M', hint: 'Max file upload size', validate: /^\d+[KMG]?$/i },
  { key: 'post_max_size', label: 'Post Max Size', placeholder: '64M', hint: 'Must be >= upload_max_filesize', validate: /^\d+[KMG]?$/i },
  { key: 'max_input_vars', label: 'Max Input Vars', placeholder: '3000', hint: 'Max form variables', validate: /^\d+$/ },
  { key: 'display_errors', label: 'Display Errors', placeholder: 'Off', hint: 'Off for production', validate: /^(On|Off|0|1)$/i },
  { key: 'error_reporting', label: 'Error Reporting', placeholder: 'E_ALL & ~E_DEPRECATED', hint: 'Error level bitmask' },
  { key: 'opcache.enable', label: 'OPcache', placeholder: '1', hint: '1 = enabled (recommended)', validate: /^[01]$/ },
  { key: 'opcache.memory_consumption', label: 'OPcache Memory', placeholder: '128', hint: 'MB for opcode cache', validate: /^\d+$/ },
  { key: 'date.timezone', label: 'Timezone', placeholder: 'UTC', hint: 'e.g. Europe/Istanbul, America/New_York' },
  { key: 'session.gc_maxlifetime', label: 'Session Lifetime', placeholder: '1440', hint: 'Seconds', validate: /^\d+$/ },
  { key: 'max_file_uploads', label: 'Max File Uploads', placeholder: '20', hint: 'Simultaneous uploads', validate: /^\d+$/ },
];

const presets: { name: string; desc: string; values: Record<string, string> }[] = [
  { name: 'WordPress', desc: '256M mem, 64M upload, OPcache on', values: { memory_limit: '256M', max_execution_time: '300', upload_max_filesize: '64M', post_max_size: '64M', max_input_vars: '3000', 'opcache.enable': '1', 'opcache.memory_consumption': '128' }},
  { name: 'Laravel', desc: '512M mem, 32M upload, OPcache on', values: { memory_limit: '512M', max_execution_time: '120', upload_max_filesize: '32M', post_max_size: '32M', 'opcache.enable': '1' }},
  { name: 'Development', desc: 'Errors on, no timeout, OPcache off', values: { memory_limit: '512M', max_execution_time: '0', display_errors: 'On', error_reporting: 'E_ALL', 'opcache.enable': '0' }},
  { name: 'Production', desc: 'Errors off, 30s timeout, OPcache on', values: { memory_limit: '256M', max_execution_time: '30', display_errors: 'Off', error_reporting: 'E_ALL & ~E_DEPRECATED & ~E_STRICT', 'opcache.enable': '1', 'opcache.memory_consumption': '128' }},
];

type Tab = 'form' | 'raw';

export default function PHPConfig() {
  const { confirmAction } = useConfirm();
  const [versions, setVersions] = useState<string[]>([]);
  const [selectedVer, setSelectedVer] = useState('');
  const [tab, setTab] = useState<Tab>('form');
  const [formValues, setFormValues] = useState<Record<string, string>>({});
  const [savedValues, setSavedValues] = useState<Record<string, string>>({});
  const [savingAll, setSavingAll] = useState(false);
  const [status, setStatus] = useState<{ ok: boolean; msg: string } | null>(null);
  const [rawContent, setRawContent] = useState('');
  const [rawDirty, setRawDirty] = useState(false);
  const rawLatestRef = useRef(''); // the editor's text now, for saves in flight
  const [rawSaving, setRawSaving] = useState(false);
  const [applyingPreset, setApplyingPreset] = useState('');
  const [restarting, setRestarting] = useState(false);
  // A load that failed must say so: rendering it as an empty php.ini / empty
  // settings invites typing into the "empty" editor and saving, which replaces
  // the real file. Each failure keeps its message; Retry bumps reloadTick.
  const [versionsLoaded, setVersionsLoaded] = useState(false);
  const [versionsError, setVersionsError] = useState('');
  const [cfgError, setCfgError] = useState('');
  const [rawError, setRawError] = useState('');
  // The php.ini file the raw editor and the settings form change (#133).
  const [iniTarget, setIniTarget] = useState<{ path: string; sapi: string } | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const statusTimerRef = useRef<ReturnType<typeof setTimeout>>(undefined);

  useEffect(() => {
    fetchPHP().then(p => {
      setVersionsError('');
      // Deduplicate versions (same version may appear as CGI + FPM + CLI)
      const seen = new Set<string>();
      const uniqueVers: string[] = [];
      for (const i of (p ?? []).filter(x => !x.disabled && x.sapi !== 'cli')) {
        const short = i.version.split('.').slice(0, 2).join('.');
        if (!seen.has(short)) {
          seen.add(short);
          uniqueVers.push(i.version);
        }
      }
      setVersions(uniqueVers);
      setVersionsLoaded(true);
      if (uniqueVers.length > 0) setSelectedVer(prev => prev || uniqueVers[0]);
    }).catch(e => {
      setVersionsError(`Could not load PHP versions: ${(e as Error).message}`);
    });
  }, [reloadTick]);

  // Latest-wins guard for version loads: switching to PHP 8.2 while 8.3's
  // config/raw fetches are still in flight must discard 8.3's late responses
  // — otherwise 8.3's values (and php.ini text) render under the 8.2
  // selector, and saving either tab writes 8.3's configuration into 8.2.
  const verLoadSeqRef = useRef(0);

  useEffect(() => {
    if (!selectedVer) return;
    const seq = ++verLoadSeqRef.current;
    fetchPHPConfig(selectedVer).then(cfg => {
      if (verLoadSeqRef.current !== seq) return; // superseded — do not commit
      const c = cfg ?? {}; setFormValues(c); setSavedValues(c);
      setCfgError('');
    }).catch(e => {
      if (verLoadSeqRef.current !== seq) return; // superseded — do not blank
      setFormValues({}); setSavedValues({});
      setCfgError(`Could not load PHP ${selectedVer} settings: ${(e as Error).message}`);
    });
    fetchPHPConfigRaw(selectedVer).then(r => {
      if (verLoadSeqRef.current !== seq) return; // superseded — do not commit
      setRawContent(r?.content ?? ''); setRawDirty(false);
      setIniTarget(r?.path ? { path: r.path, sapi: r.sapi ?? '' } : null);
      setRawError('');
    }).catch(e => {
      if (verLoadSeqRef.current !== seq) return; // superseded — do not blank
      setRawContent('');
      setIniTarget(null);
      setRawError(`Could not read php.ini for PHP ${selectedVer}: ${(e as Error).message}`);
    });
  }, [selectedVer, reloadTick]);

  const showStatus = (ok: boolean, msg: string) => {
    setStatus({ ok, msg });
    // The timer of an earlier message would take this one away (F73756).
    clearTimeout(statusTimerRef.current);
    statusTimerRef.current = setTimeout(() => setStatus(null), 4000);
  };

  const handleRestart = async () => {
    if (!selectedVer) return;
    setRestarting(true);
    try {
      await restartPHP(selectedVer);
      showStatus(true, `PHP ${selectedVer} restarted`);
    } catch (e) {
      showStatus(false, (e as Error).message);
    } finally {
      setRestarting(false);
    }
  };

  const dirtyKeys = popularSettings.filter(s => (formValues[s.key] ?? '') !== (savedValues[s.key] ?? '')).map(s => s.key);
  const hasDirty = dirtyKeys.length > 0;

  // Confirm before discarding unsaved changes in either tab.
  const confirmDiscard = async (): Promise<boolean> => {
    if (hasDirty) return confirmAction({
      title: 'Discard unsaved settings?',
      message: 'You have unsaved settings changes. They will be lost if you continue.',
      confirmLabel: 'Discard',
      variant: 'warning',
    });
    if (rawDirty) return confirmAction({
      title: 'Discard unsaved php.ini changes?',
      message: 'You have unsaved php.ini changes. They will be lost if you continue.',
      confirmLabel: 'Discard',
      variant: 'warning',
    });
    return true;
  };

  // Convert a php.ini size literal (e.g. "64M", "512K", "1g") to bytes.
  const parseIniSize = (v: string): number | null => {
    const m = /^(\d+)([kmgKMG]?)$/.exec(v.trim());
    if (!m) return null;
    const n = Number(m[1]);
    const u = m[2].toLowerCase();
    if (u === 'k') return n * 1024;
    if (u === 'm') return n * 1024 * 1024;
    if (u === 'g') return n * 1024 * 1024 * 1024;
    return n;
  };

  // Brings the raw editor up to date after settings were written to php.ini:
  // saving its old text would put the old settings back (F73174).
  const syncRaw = async (seq: number) => {
    try {
      const r = await fetchPHPConfigRaw(selectedVer);
      if (verLoadSeqRef.current !== seq) return;
      setRawContent(r?.content ?? ''); setRawDirty(false);
      setRawError('');
    } catch (e) {
      if (verLoadSeqRef.current !== seq) return;
      setRawContent('');
      setRawError(`Could not read php.ini for PHP ${selectedVer}: ${(e as Error).message}`);
    }
  };

  const handleSaveAll = async () => {
    // Validate all dirty keys first
    for (const key of dirtyKeys) {
      const setting = popularSettings.find(s => s.key === key);
      const value = formValues[key] ?? '';
      // An empty value is not PHP's default: PHP reads it as 0 or off (F73438).
      if (setting?.validate && !setting.validate.test(value)) {
        showStatus(false, value ? `Invalid value for ${key}: "${value}"` : `${key} cannot be empty: PHP would read it as 0`);
        return;
      }
    }
    // Cross-field: a post_max_size below upload_max_filesize caps uploads; 0 is no limit.
    const postBytes = parseIniSize(formValues.post_max_size ?? '');
    const uploadBytes = parseIniSize(formValues.upload_max_filesize ?? '');
    if (postBytes !== null && uploadBytes !== null && postBytes !== 0 && postBytes < uploadBytes) {
      showStatus(false, `post_max_size (${formValues.post_max_size}) must be >= upload_max_filesize (${formValues.upload_max_filesize})`);
      return;
    }
    const seq = verLoadSeqRef.current;
    setSavingAll(true);
    const stored: Record<string, string> = {};
    try {
      let restarted = false;
      for (const key of dirtyKeys) {
        const res = await updatePHPConfigKey(selectedVer, key, formValues[key] ?? '') as { status: string; restarted?: boolean };
        stored[key] = formValues[key] ?? '';
        if (res?.restarted) restarted = true;
      }
      await syncRaw(seq);
      if (verLoadSeqRef.current !== seq) return; // version switched mid-save
      setSavedValues({ ...formValues });
      showStatus(true, `${dirtyKeys.length} setting${dirtyKeys.length > 1 ? 's' : ''} saved${restarted ? ' — PHP restarted' : ''}`);
    } catch (e) {
      await syncRaw(seq); // the keys before the failed one are stored
      if (verLoadSeqRef.current !== seq) return;
      setSavedValues(prev => ({ ...prev, ...stored })); // F73511
      showStatus(false, (e as Error).message);
    } finally {
      setSavingAll(false);
    }
  };

  const handlePreset = async (preset: typeof presets[0]) => {
    const seq = verLoadSeqRef.current;
    setApplyingPreset(preset.name);
    const stored: Record<string, string> = {};
    try {
      let restarted = false;
      for (const [k, v] of Object.entries(preset.values)) {
        const res = await updatePHPConfigKey(selectedVer, k, v) as { status: string; restarted?: boolean };
        stored[k] = v;
        if (res?.restarted) restarted = true;
      }
      await syncRaw(seq);
      if (verLoadSeqRef.current !== seq) return;
      setFormValues(prev => ({ ...prev, ...preset.values }));
      setSavedValues(prev => ({ ...prev, ...preset.values }));
      showStatus(true, `${preset.name} preset applied (${Object.keys(preset.values).length} settings)${restarted ? ' — PHP restarted' : ''}`);
    } catch (e) {
      await syncRaw(seq);
      if (verLoadSeqRef.current !== seq) return;
      setFormValues(prev => ({ ...prev, ...stored })); // F73511
      setSavedValues(prev => ({ ...prev, ...stored }));
      showStatus(false, (e as Error).message);
    } finally {
      setApplyingPreset('');
    }
  };

  const handleRawSave = async () => {
    const seq = verLoadSeqRef.current;
    rawLatestRef.current = rawContent;
    setRawSaving(true);
    try {
      const res = await savePHPConfigRaw(selectedVer, rawContent) as { status: string; restarted?: boolean };
      if (verLoadSeqRef.current !== seq) return; // version switched mid-save
      setRawDirty(rawLatestRef.current !== rawContent); // typed meanwhile: not saved (F73179)
      showStatus(true, `php.ini saved${res?.restarted ? ' — PHP restarted' : ''}`);
      fetchPHPConfig(selectedVer).then(cfg => {
        if (verLoadSeqRef.current !== seq) return; // superseded re-sync
        const c = cfg ?? {}; setFormValues(c); setSavedValues(c);
      }).catch(() => {});
    } catch (e) {
      if (verLoadSeqRef.current !== seq) return; // superseded — do not surface
      showStatus(false, (e as Error).message);
    } finally {
      setRawSaving(false);
    }
  };

  if (versionsLoaded && versions.length === 0 && !versionsError) {
    return (
      <div className="space-y-6">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">PHP Configuration</h1>
          <p className="mt-1 text-sm text-muted-foreground">Edit php.ini. PHP restarts after saving.</p>
        </div>
        <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
          <FileCode size={40} className="mx-auto mb-3 text-muted-foreground" />
          <p className="font-medium text-foreground">No PHP found</p>
          <p className="mt-1 text-sm text-muted-foreground">
            Install a version on the <RouterLink to="/php" className="text-brand hover:underline">PHP page</RouterLink> to change its settings here.
          </p>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">PHP Configuration</h1>
          <p className="mt-1 text-sm text-muted-foreground">Edit php.ini. PHP restarts after saving.</p>
        </div>
        {selectedVer && (
          <button onClick={handleRestart} disabled={restarting}
            className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50">
            <RotateCw size={16} className={restarting ? 'animate-spin' : ''} />
            {restarting ? 'Restarting...' : 'Restart PHP'}
          </button>
        )}
      </div>

      {/* Version + tab selector */}
      <div className="flex flex-wrap items-center gap-3">
        <label htmlFor="php-config-version" className="text-sm text-muted-foreground">Version</label>
        <select
          id="php-config-version"
          value={selectedVer}
          onChange={async e => {
            // Capture the picked value BEFORE awaiting: React restores a
            // controlled select to its committed value synchronously after
            // the change event dispatch, so e.target.value read after the
            // await is the OLD version — the switch would silently never
            // happen and the select would snap back.
            const next = e.target.value;
            if (!await confirmDiscard()) {
              e.target.value = selectedVer;
              return;
            }
            setCfgError('');
            setRawError('');
            setSelectedVer(next);
          }}
          className="rounded-md border border-border bg-card px-3 py-2 text-sm text-foreground outline-none focus:border-brand">
          {versions.map(v => <option key={v} value={v}>PHP {v}</option>)}
        </select>
      </div>

      <div className="flex overflow-x-auto border-b border-border">
        {([['form', 'Settings'], ['raw', 'Raw php.ini']] as const).map(([id, label]) => (
          <button key={id} onClick={async () => { if (tab !== id && await confirmDiscard()) setTab(id); }}
            className={`whitespace-nowrap border-b-2 px-4 py-3 text-sm font-medium transition ${tab === id ? 'border-brand text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
            {label}
          </button>
        ))}
      </div>

      {status && (
        <div className={`flex items-center gap-2 rounded-md px-4 py-3 text-sm ${status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'}`}>
          {status.ok ? <CheckCircle size={16} className="shrink-0" /> : <XCircle size={16} className="shrink-0" />} {status.msg}
        </div>
      )}

      {(versionsError || cfgError || rawError) && (
        <div className="flex items-center justify-between gap-3 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <div className="space-y-0.5">
            {[versionsError, cfgError, rawError].filter(Boolean).map(m => <p key={m}>{m}</p>)}
          </div>
          <button onClick={async () => { if (await confirmDiscard()) setReloadTick(t => t + 1); }}
            className="shrink-0 rounded-md border border-border bg-card px-3 py-1.5 text-sm text-card-foreground hover:bg-accent">
            Retry
          </button>
        </div>
      )}

      {iniTarget && (
        <p className="break-words text-xs text-muted-foreground" data-testid="php-ini-target">
          Editing <span className="font-mono text-foreground">{iniTarget.path}</span>
          {' '}({iniTarget.sapi === 'fpm-fcgi' ? 'PHP-FPM: used by domains on the system php-fpm socket' : iniTarget.sapi === 'cgi-fcgi' ? 'php-cgi: used by UWAS-managed PHP workers' : iniTarget.sapi})
        </p>
      )}

      {/* Settings tab */}
      {tab === 'form' && (<>
        {/* Quick Presets */}
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="mb-3 text-base font-semibold text-foreground">
            Quick presets
          </h2>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {presets.map(p => (
              <button key={p.name} onClick={() => handlePreset(p)}
                disabled={!!applyingPreset}
                className="rounded-lg border border-border bg-background px-3 py-2.5 text-left transition hover:border-brand/50 hover:bg-accent disabled:opacity-50">
                <p className="flex items-center gap-2 text-sm font-medium text-foreground">
                  {applyingPreset === p.name ? <RefreshCw size={14} className="animate-spin" /> : null}
                  {p.name}
                </p>
                <p className="mt-0.5 text-xs text-muted-foreground">{p.desc}</p>
              </button>
            ))}
          </div>
        </div>

        {/* Settings form */}
        <div className="rounded-lg border border-border bg-card divide-y divide-border">
          {popularSettings.map(s => {
            const value = formValues[s.key] ?? '';
            const dirty = value !== (savedValues[s.key] ?? '');
            const invalid = s.validate && (dirty || value) && !s.validate.test(value);
            return (
              <div key={s.key} className={`flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3 ${dirty ? 'bg-brand/5' : ''}`}>
                <div className="min-w-0 flex-1 basis-56">
                  <label htmlFor={`ini-${s.key}`} className="text-sm font-medium text-foreground">{s.label}</label>
                  <p className="mt-0.5 text-xs text-muted-foreground"><code>{s.key}</code>: {s.hint}</p>
                </div>
                <div>
                  <input
                    id={`ini-${s.key}`}
                    aria-invalid={!!invalid}
                    value={value}
                    disabled={!!cfgError}
                    onChange={e => setFormValues(prev => ({ ...prev, [s.key]: e.target.value }))}
                    placeholder={s.placeholder}
                    className={`w-44 rounded-md border px-3 py-2 text-sm font-mono text-foreground outline-none ${
                      invalid ? 'border-red-500 bg-red-500/5' : dirty ? 'border-brand bg-brand/5' : 'border-border bg-background focus:border-brand'
                    }`}
                  />
                  {invalid && <p className="mt-1 text-xs text-red-400">Invalid format</p>}
                </div>
              </div>
            );
          })}
        </div>

        {/* Save All button */}
        <div className="flex justify-end">
          <button
            onClick={handleSaveAll}
            disabled={!hasDirty || savingAll || !!cfgError}
            className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
            {savingAll ? <RefreshCw size={16} className="animate-spin" /> : <Save size={16} />}
            {savingAll ? 'Saving...' : hasDirty ? `Save ${dirtyKeys.length} change${dirtyKeys.length > 1 ? 's' : ''}` : 'No changes'}
          </button>
        </div>
      </>)}

      {/* Raw editor tab */}
      {tab === 'raw' && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-sm text-muted-foreground">
              The whole php.ini file. PHP restarts after saving.
            </p>
            <button onClick={handleRawSave} disabled={rawSaving || !rawDirty || !!rawError}
              className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
              {rawSaving ? <RefreshCw size={16} className="animate-spin" /> : <Save size={16} />}
              {rawSaving ? 'Saving...' : 'Save php.ini'}
            </button>
          </div>
          <textarea
            value={rawContent}
            readOnly={!!rawError}
            onChange={e => { rawLatestRef.current = e.target.value; setRawContent(e.target.value); setRawDirty(true); }}
            spellCheck={false}
            aria-label="php.ini"
            className="h-[60vh] w-full rounded-lg border border-border bg-background px-4 py-3 font-mono text-xs text-foreground outline-none focus:border-brand resize-none leading-relaxed"
          />
        </div>
      )}
    </div>
  );
}
