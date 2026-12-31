import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useNavigate } from 'react-router';
import { CornerDownLeft, Search } from 'lucide-react';
import { fetchDomains, type FeaturesMap } from '@/lib/api';
import { searchNav } from './nav';

/** Jump to any page or site by typing a few letters of it. */
export default function QuickSearch({ features, onClose, onNavigate }: {
  features: FeaturesMap;
  onClose: () => void;
  onNavigate: () => void;
}) {
  const navigate = useNavigate();
  const inputRef = useRef<HTMLInputElement>(null);
  const activeRef = useRef<HTMLLIElement>(null);
  const [query, setQuery] = useState('');
  const [index, setIndex] = useState(0);
  const [hosts, setHosts] = useState<string[]>([]);

  useEffect(() => {
    const before = document.activeElement;
    inputRef.current?.focus();
    return () => {
      if (before instanceof HTMLElement) before.focus();
    };
  }, []);

  useEffect(() => {
    let live = true;
    // Pages are searchable without the list, so a failure needs no message.
    fetchDomains().then(d => { if (live) setHosts(d.map(x => x.host)); }).catch(() => {});
    return () => { live = false; };
  }, []);

  const results = searchNav(query, hosts);
  const active = Math.min(index, results.length - 1);

  useEffect(() => {
    activeRef.current?.scrollIntoView?.({ block: 'nearest' });
  }, [active, query]);

  const go = (i: number) => {
    const target = results[i];
    if (!target) return;
    onClose();
    onNavigate();
    navigate(target.to);
  };

  const onKeyDown = (e: React.KeyboardEvent) => {
    // Enter and the arrows belong to the input method while it is composing.
    if (e.nativeEvent.isComposing) return;
    if (e.key === 'Escape' || ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k')) onClose();
    else if (e.key === 'ArrowDown') setIndex(results.length ? (active + 1) % results.length : 0);
    else if (e.key === 'ArrowUp') setIndex(results.length ? (active - 1 + results.length) % results.length : 0);
    else if (e.key === 'Enter') go(active);
    else if (e.key !== 'Tab') return; // Tab stays in the dialog: the input is its only stop
    e.preventDefault();
    e.stopPropagation();
  };

  return createPortal(
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/50 p-3 pt-[12vh]"
      onMouseDown={e => { if (e.target === e.currentTarget) onClose(); }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Quick search"
        onKeyDown={onKeyDown}
        className="flex max-h-[70vh] w-full max-w-lg flex-col overflow-hidden rounded-lg border border-border bg-card shadow-2xl"
      >
        <div className="flex items-center gap-3 border-b border-border px-4">
          <Search size={16} className="shrink-0 text-sidebar-foreground" />
          <input
            ref={inputRef}
            value={query}
            onChange={e => { setQuery(e.target.value); setIndex(0); }}
            role="combobox"
            aria-expanded="true"
            aria-controls="quick-search-results"
            aria-activedescendant={results.length ? `quick-search-${active}` : undefined}
            aria-label="Go to page or site"
            placeholder="Go to page or site…"
            autoComplete="off"
            spellCheck={false}
            className="h-12 min-w-0 flex-1 bg-transparent text-sm text-foreground outline-none placeholder:text-sidebar-foreground"
          />
          <kbd className="rounded border border-border px-1.5 py-0.5 font-mono text-[10px] text-sidebar-foreground">Esc</kbd>
        </div>
        <ul id="quick-search-results" role="listbox" aria-label="Results" className="overflow-y-auto p-2">
          {results.map((r, i) => {
            const Icon = r.icon;
            const off = r.featureKey && features[r.featureKey]?.enabled === false;
            return (
              <li
                key={r.to}
                id={`quick-search-${i}`}
                ref={i === active ? activeRef : undefined}
                role="option"
                aria-selected={i === active}
                onMouseMove={() => setIndex(i)}
                onClick={() => go(i)}
                className={`flex min-h-11 cursor-pointer items-center gap-3 rounded-md px-3 text-sm lg:min-h-9 ${
                  i === active ? 'bg-primary/20 text-foreground' : 'text-sidebar-foreground'
                }`}
              >
                <Icon size={16} className="shrink-0" />
                <span className="truncate font-medium text-foreground">{r.label}</span>
                {off && <span className="text-xs">off</span>}
                <span className="ml-auto shrink-0 text-xs">{r.hint}</span>
                <CornerDownLeft size={14} className={`shrink-0 ${i === active ? '' : 'invisible'}`} />
              </li>
            );
          })}
        </ul>
        {!results.length && (
          <p role="status" className="px-4 pb-6 pt-4 text-center text-sm text-sidebar-foreground">
            Nothing matches “{query}”.
          </p>
        )}
      </div>
    </div>,
    document.body,
  );
}
