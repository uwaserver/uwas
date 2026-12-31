import { useEffect, useState } from 'react';
import { fetchSystem } from '@/lib/api';

/** The folder new sites are created in (global.web_root), without a slash at
 *  the end. The server's own default until it has answered. */
export function useWebRoot(): string {
  const [webRoot, setWebRoot] = useState('/var/www');
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const root = (await fetchSystem())?.web_root;
        if (root && !cancelled) setWebRoot(root.replace(/\/+$/, ''));
      } catch { /* only a hint: the default stays */ }
    })();
    return () => { cancelled = true; };
  }, []);
  return webRoot;
}
