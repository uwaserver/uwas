import { useState, useEffect, useCallback, useRef } from 'react';
import {
  Save, RotateCcw, CheckCircle, XCircle, FileCode, ChevronRight, AlertTriangle,
} from 'lucide-react';
import {
  fetchConfigRaw, saveConfigRaw,
  fetchDomainConfigRaw, saveDomainConfigRaw,
  fetchDomains, type DomainData,
} from '@/lib/api';
import { addDebugLog } from '@/lib/debugLog';
import { useConfirm } from '@/components/useConfirm';
import { useLoadEffect } from '@/hooks/useLoadEffect';

interface ConfigFile {
  id: string;
  label: string;
  host?: string;
}

export default function ConfigEditor() {
  const { confirmAction } = useConfirm();
  const [files, setFiles] = useState<ConfigFile[]>([{ id: '__main__', label: 'Main Config' }]);
  const [activeFile, setActiveFile] = useState('__main__');
  const [content, setContent] = useState('');
  const [originalContent, setOriginalContent] = useState('');
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);
  const [validationError, setValidationError] = useState('');
  // The editor is blanked when a load fails; keep it read-only (and Save off)
  // until a Reload succeeds, or typing into the "empty" editor and saving would
  // replace the real configuration file.
  const [loadFailed, setLoadFailed] = useState(false);

  const isDirty = content !== originalContent;

  // Warn before navigating away with unsaved changes. Setting returnValue is
  // legacy but still needed — preventDefault alone is a no-op on Safari and
  // pre-2023 Firefox.
  useEffect(() => {
    const handler = (e: BeforeUnloadEvent) => {
      if (isDirty) { e.preventDefault(); e.returnValue = ''; }
    };
    window.addEventListener('beforeunload', handler);
    return () => window.removeEventListener('beforeunload', handler);
  }, [isDirty]);

  // In-app navigation (sidebar click, Reload button) bypasses beforeunload
  // entirely — those branches must check this themselves.
  const confirmDiscard = useCallback(async () => {
    if (!isDirty) return true;
    return confirmAction({
      title: 'Discard unsaved changes?',
      message: 'You have unsaved changes. They will be lost if you continue.',
      confirmLabel: 'Discard',
      variant: 'warning',
    });
  }, [confirmAction, isDirty]);

  // Load domain list for sidebar
  useEffect(() => {
    fetchDomains()
      .then((domains: DomainData[]) => {
        const domainFiles: ConfigFile[] = domains.map((d) => ({
          id: `domain:${d.host}`,
          label: d.host,
          host: d.host,
        }));
        setFiles([{ id: '__main__', label: 'Main Config' }, ...domainFiles]);
      })
      .catch(() => addDebugLog({ level: 'warn', scope: 'config', message: 'Failed to load domain list for sidebar' }));
  }, []);

  // Latest-wins guard for loadContent: switching files (or Reload) while a
  // fetch is in flight starts a newer load; the older one must not commit
  // content, the dirty baseline, or the error state for a file the user is
  // no longer editing — otherwise a slow stale response could leave file A's
  // YAML in the editor (and in the save path) under file B's host.
  const loadSeqRef = useRef(0);

  // Load content for active file
  const loadContent = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setStatus(null);
    setValidationError('');
    setLoadFailed(false);
    try {
      let result: { content: string };
      if (activeFile === '__main__') {
        result = await fetchConfigRaw();
      } else {
        const host = activeFile.replace('domain:', '');
        result = await fetchDomainConfigRaw(host);
      }
      if (loadSeqRef.current !== seq) return; // superseded — do not commit
      setContent(result.content);
      setOriginalContent(result.content);
    } catch (e) {
      if (loadSeqRef.current !== seq) return; // superseded — do not surface
      setStatus({ ok: false, message: (e as Error).message });
      setContent('');
      setOriginalContent('');
      setLoadFailed(true);
    } finally {
      if (loadSeqRef.current === seq) setLoading(false);
    }
  }, [activeFile]);

  useLoadEffect(loadContent);

  // Simple YAML validation
  const validateYaml = (text: string): string => {
    const lines = text.split('\n');
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      // Check for tabs (YAML uses spaces)
      if (line.includes('\t')) {
        return `Line ${i + 1}: Tab characters not allowed in YAML, use spaces`;
      }
      // Check for very basic indentation consistency
      if (line.match(/^\s+/) && line.trimStart().startsWith('- ')) {
        continue; // list items are fine
      }
    }
    return '';
  };

  const handleContentChange = (value: string) => {
    setContent(value);
    const err = validateYaml(value);
    setValidationError(err);
  };

  const handleSave = async () => {
    if (validationError || loadFailed) return;
    setSaving(true);
    setStatus(null);
    try {
      if (activeFile === '__main__') {
        await saveConfigRaw(content);
      } else {
        const host = activeFile.replace('domain:', '');
        await saveDomainConfigRaw(host, content);
      }
      setOriginalContent(content);
      setStatus({ ok: true, message: 'Configuration saved successfully' });
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setSaving(false);
    }
  };

  const handleReload = async () => {
    if (!await confirmDiscard()) return;
    void loadContent();
  };

  const handleSelectFile = async (id: string) => {
    if (id === activeFile) return;
    if (!await confirmDiscard()) return;
    setActiveFile(id);
  };

  const activeLabel = files.find((f) => f.id === activeFile)?.label ?? '';

  return (
    <div className="space-y-6">
      {/* Header */}
      <div>
        <h1 className="text-2xl font-semibold tracking-tight text-foreground">Config Editor</h1>
        <p className="text-sm text-muted-foreground">Edit YAML configuration files</p>
      </div>

      <div className="flex flex-col gap-4 md:flex-row" style={{ minHeight: 'calc(100vh - 220px)' }}>
        {/* File sidebar */}
        <div className="shrink-0 rounded-lg md:w-56 border border-border bg-card">
          <div className="border-b border-border px-4 py-3">
            <h2 className="text-sm font-semibold text-foreground">
                            Config files
            </h2>
          </div>
          <div className="space-y-0.5 p-2">
            {files.map((f) => (
              <button
                key={f.id}
                onClick={() => handleSelectFile(f.id)}
                className={`flex w-full items-center gap-2 rounded-md px-3 py-2 text-left text-sm transition-colors ${
                  activeFile === f.id
                    ? 'bg-brand/20 text-brand'
                    : 'text-muted-foreground hover:bg-accent hover:text-foreground'
                }`}
              >
                <FileCode size={16} className="shrink-0" />
                <span className="truncate">{f.label}</span>
                {activeFile === f.id && (
                  <ChevronRight size={14} className="ml-auto shrink-0" />
                )}
              </button>
            ))}
          </div>
        </div>

        {/* Editor area */}
        <div className="flex min-w-0 flex-1 flex-col rounded-lg border border-border bg-card">
          {/* Toolbar */}
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
            <div className="flex items-center gap-3">
              <span className="text-sm font-medium text-card-foreground">{activeLabel}</span>
              {isDirty && (
                <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-xs font-medium text-amber-400">
                  Modified
                </span>
              )}
              {validationError ? (
                <span className="flex items-center gap-1 text-xs text-red-400">
                  <XCircle size={14} /> Invalid
                </span>
              ) : content ? (
                <span className="flex items-center gap-1 text-xs text-emerald-400">
                  <CheckCircle size={14} /> Valid
                </span>
              ) : null}
            </div>
            <div className="flex items-center gap-2">
              <button
                onClick={handleReload}
                disabled={loading}
                className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50"
              >
                <RotateCcw size={16} /> Reload
              </button>
              <button
                onClick={handleSave}
                disabled={saving || !isDirty || !!validationError || loadFailed}
                className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-50"
              >
                <Save size={16} /> {saving ? 'Saving...' : 'Save'}
              </button>
            </div>
          </div>

          {/* Status messages */}
          {status && (
            <div
              className={`flex items-center gap-2 border-b border-border px-4 py-2 text-sm ${
                status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'
              }`}
            >
              {status.ok ? <CheckCircle size={14} /> : <XCircle size={14} />}
              {status.message}
            </div>
          )}

          {/* Validation error */}
          {validationError && (
            <div className="flex items-center gap-2 border-b border-border bg-amber-500/10 px-4 py-2 text-sm text-amber-400">
              <AlertTriangle size={14} />
              {validationError}
            </div>
          )}

          {/* Text editor */}
          <div className="relative flex min-h-[50vh] flex-1 flex-col">
            {loading ? (
              <div className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
                Loading configuration...
              </div>
            ) : (
              <textarea aria-label="Configuration YAML"
                value={content}
                readOnly={loadFailed}
                onChange={(e) => handleContentChange(e.target.value)}
                spellCheck={false}
                className="w-full flex-1 resize-none rounded-b-lg bg-background p-4 font-mono text-sm leading-relaxed text-foreground outline-none placeholder:text-muted-foreground"
                placeholder="# YAML configuration..."
                style={{ tabSize: 2 }}
              />
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
