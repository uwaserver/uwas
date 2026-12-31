import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { AlertTriangle, Info, X } from 'lucide-react';
import { ConfirmContext, type BaseDialogOptions, type PromptOptions } from './useConfirm';

type DialogVariant = 'danger' | 'warning' | 'info';

type DialogState =
  | { kind: 'confirm'; options: BaseDialogOptions; resolve: (value: boolean) => void }
  | { kind: 'prompt'; options: PromptOptions; value: string; resolve: (value: string | null) => void };

const variantClasses: Record<DialogVariant, { icon: string; button: string }> = {
  danger: {
    icon: 'bg-red-500/10 text-red-400',
    button: 'bg-red-600 text-white hover:bg-red-700',
  },
  warning: {
    icon: 'bg-amber-500/10 text-amber-400',
    button: 'bg-amber-600 text-white hover:bg-amber-700',
  },
  info: {
    icon: 'bg-brand/10 text-brand',
    button: 'bg-primary text-primary-foreground hover:bg-primary-hover',
  },
};

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const dialogRef = useRef<HTMLDivElement>(null);

  const pendingRef = useRef<DialogState | null>(null);
  const openerRef = useRef<HTMLElement | null>(null);

  const cancelPending = useCallback(() => {
    const pending = pendingRef.current;
    pendingRef.current = null;
    if (pending?.kind === 'confirm') pending.resolve(false);
    else pending?.resolve(null);
  }, []);

  const restoreFocus = useCallback(() => {
    const opener = openerRef.current;
    openerRef.current = null;
    if (opener?.isConnected) opener.focus();
  }, []);

  const openDialog = useCallback((next: DialogState) => {
    const replacing = pendingRef.current !== null;
    cancelPending();
    if (!replacing) {
      openerRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    }
    pendingRef.current = next;
    setDialog(next);
  }, [cancelPending]);

  useEffect(() => () => {
    cancelPending();
    restoreFocus();
  }, [cancelPending, restoreFocus]);

  const confirmAction = useCallback((options: BaseDialogOptions) => new Promise<boolean>((resolve) => {
    openDialog({ kind: 'confirm', options, resolve });
  }), [openDialog]);

  const promptText = useCallback((options: PromptOptions) => new Promise<string | null>((resolve) => {
    openDialog({ kind: 'prompt', options, value: options.defaultValue ?? '', resolve });
  }), [openDialog]);

  const value = useMemo(() => ({ confirmAction, promptText }), [confirmAction, promptText]);

  const closeConfirm = (result: boolean) => {
    if (dialog?.kind !== 'confirm' || pendingRef.current?.resolve !== dialog.resolve) return;
    pendingRef.current = null;
    dialog.resolve(result);
    setDialog(null);
    restoreFocus();
  };

  const closePrompt = (result: string | null) => {
    if (dialog?.kind !== 'prompt' || pendingRef.current?.resolve !== dialog.resolve) return;
    pendingRef.current = null;
    dialog.resolve(result);
    setDialog(null);
    restoreFocus();
  };

  // Escape closes; Tab stays inside the active modal.
  useEffect(() => {
    if (!dialog) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        if (pendingRef.current?.resolve !== dialog.resolve) return;
        cancelPending();
        setDialog(null);
        restoreFocus();
        return;
      }
      if (e.key === 'Tab' && dialogRef.current) {
        const container = dialogRef.current;
        const focusable = container.querySelectorAll<HTMLElement>(
          'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
        );
        const first = focusable[0];
        const last = focusable[focusable.length - 1];
        if (!first) {
          e.preventDefault();
          container.focus();
        } else if (e.shiftKey && (document.activeElement === first || document.activeElement === container)) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [dialog, cancelPending, restoreFocus]);

  // Focus the dialog container when it opens — but only if no descendant
  // already has focus (e.g. an input with autoFocus).
  useEffect(() => {
    if (dialog && dialogRef.current && !dialogRef.current.contains(document.activeElement)) {
      dialogRef.current.focus();
    }
  }, [dialog]);

  const submitPrompt = (e: FormEvent) => {
    e.preventDefault();
    if (dialog?.kind === 'prompt') closePrompt(dialog.value);
  };

  const updatePromptValue = (value: string) => {
    setDialog(current => current?.kind === 'prompt' ? { ...current, value } : current);
  };

  const opts = dialog?.options;
  const variant = opts?.variant ?? 'warning';
  const styles = variantClasses[variant];

  return (
    <ConfirmContext.Provider value={value}>
      {children}
      {dialog && opts && (
        <div className="fixed inset-0 z-[70] flex items-center justify-center bg-black/60 p-4 backdrop-blur-sm" onClick={() => dialog.kind === 'confirm' ? closeConfirm(false) : closePrompt(null)}>
          <div
            ref={dialogRef}
            role="dialog"
            aria-modal="true"
            aria-labelledby="confirm-modal-title"
            tabIndex={-1}
            className="w-full max-w-md rounded-xl border border-border bg-card p-5 shadow-2xl outline-none"
            onClick={e => e.stopPropagation()}
          >
            <div className="mb-4 flex items-start justify-between gap-3">
              <div className="flex items-center gap-3">
                <div className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-lg ${styles.icon}`}>
                  {variant === 'info' ? <Info size={17} /> : <AlertTriangle size={17} />}
                </div>
                <div>
                  <h2 id="confirm-modal-title" className="text-sm font-semibold text-foreground">{opts.title}</h2>
                  {opts.message && <div className="mt-1 text-xs leading-relaxed text-muted-foreground">{opts.message}</div>}
                </div>
              </div>
              <button
                type="button"
                onClick={() => dialog.kind === 'confirm' ? closeConfirm(false) : closePrompt(null)}
                className="rounded-md p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
                aria-label="Close"
              >
                <X size={16} />
              </button>
            </div>

            {dialog.kind === 'prompt' ? (
              <form onSubmit={submitPrompt} className="space-y-4">
                {dialog.options.multiline ? (
                  <textarea aria-label={dialog.options.title}
                    value={dialog.value}
                    onChange={e => updatePromptValue(e.target.value)}
                    placeholder={dialog.options.placeholder}
                    autoFocus
                    className="h-40 w-full resize-none rounded-md border border-border bg-background px-3 py-2.5 font-mono text-sm text-foreground outline-none focus:border-brand"
                  />
                ) : (
                  <input aria-label={dialog.options.title}
                    value={dialog.value}
                    onChange={e => updatePromptValue(e.target.value)}
                    placeholder={dialog.options.placeholder}
                    autoFocus
                    className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand"
                  />
                )}
                <div className="flex gap-2">
                  <button type="button" onClick={() => closePrompt(null)} className="flex-1 rounded-md border border-border bg-card py-2 text-sm text-card-foreground hover:bg-accent">
                    {opts.cancelLabel ?? 'Cancel'}
                  </button>
                  <button type="submit" className={`flex-1 rounded-md py-2 text-sm font-medium ${styles.button}`}>
                    {opts.confirmLabel ?? 'Continue'}
                  </button>
                </div>
              </form>
            ) : (
              <div className="flex gap-2">
                <button type="button" onClick={() => closeConfirm(false)} className="flex-1 rounded-md border border-border bg-card py-2 text-sm text-card-foreground hover:bg-accent">
                  {opts.cancelLabel ?? 'Cancel'}
                </button>
                <button type="button" onClick={() => closeConfirm(true)} className={`flex-1 rounded-md py-2 text-sm font-medium ${styles.button}`}>
                  {opts.confirmLabel ?? 'Confirm'}
                </button>
              </div>
            )}
          </div>
        </div>
      )}
    </ConfirmContext.Provider>
  );
}
