import { useEffect } from 'react';

/**
 * Runs an async loader after mount, and again whenever the loader changes
 * (a useCallback whose deps changed, e.g. a new domain in the URL).
 *
 * The loaders this is for set state from their fetch results, after an
 * await. react-hooks/set-state-in-effect reads an async function's body as
 * synchronous and reports those calls as cascading renders when the loader
 * is called from a page's own effect; this one shared effect is the place
 * where that pattern is accepted. Loaders that are not async, or that set
 * state before their first await other than a loading/error reset, do not
 * belong here.
 */
export function useLoadEffect(load: () => unknown) {
  useEffect(() => {
    void load();
  }, [load]);
}
