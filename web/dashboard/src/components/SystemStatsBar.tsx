import { useState } from 'react';
import { Cpu, HardDrive, MemoryStick, Activity } from 'lucide-react';
import { fetchSystem, type SystemInfo } from '@/lib/api';
import { usePolling } from '@/hooks/usePolling';

export default function SystemStatsBar() {
  const [sys, setSys] = useState<SystemInfo | null>(null);

  usePolling(() => fetchSystem().then(setSys).catch(() => {}), 2000);

  if (!sys) return null;

  const ramPct = sys.ram_total_bytes && sys.ram_available_bytes != null
    ? Math.round(((sys.ram_total_bytes - sys.ram_available_bytes) / sys.ram_total_bytes) * 100)
    : null;

  const diskPct = sys.disk_total_bytes && sys.disk_free_bytes != null // 0 is a full disk
    ? Math.round(((sys.disk_total_bytes - sys.disk_free_bytes) / sys.disk_total_bytes) * 100)
    : null;

  return (
    <div className="fixed top-0 left-0 right-0 z-30 flex h-11 items-center gap-3 overflow-x-auto whitespace-nowrap border-b border-border bg-background/95 backdrop-blur pl-14 pr-4 text-xs *:shrink-0 sm:gap-4 lg:left-(--sidebar-width) lg:h-8 lg:pl-4">
      {/* CPU */}
      <div className="flex items-center gap-1.5 text-muted-foreground" title={`Load: ${sys.load_1m || '?'} (1m), ${sys.load_5m || '?'} (5m)`}>
        <Cpu size={12} />
        <span>{sys.cpus} CPU{/*</span><span className="font-mono text-foreground">{sys.load_1m || '--'}</span>*/}</span>
        {sys.load_1m && (
          <span className="font-mono text-foreground">{sys.load_1m}</span>
        )}
      </div>

      <div className="h-3 w-px bg-border" />

      {/* RAM */}
      <div className="flex items-center gap-1.5 text-muted-foreground" title="RAM usage">
        <MemoryStick size={12} />
        <span>RAM</span>
        <span className="font-mono text-foreground">
          {sys.ram_total_human || '--'}
          {ramPct !== null && (
            <span className={ramPct > 80 ? 'text-red-400' : ramPct > 60 ? 'text-amber-400' : 'text-emerald-400'}>
              {' '}{ramPct}%
            </span>
          )}
        </span>
      </div>

      <div className="h-3 w-px bg-border" />

      {/* Disk */}
      <div className="flex items-center gap-1.5 text-muted-foreground" title="Disk usage">
        <HardDrive size={12} />
        <span>Disk</span>
        <span className="font-mono text-foreground">
          {/* disk_used_human is the web-root size, not the filesystem usage the
              percentage below is based on, so show the free space instead. */}
          {sys.disk_free_human ? `${sys.disk_free_human} free` : sys.disk_total_human || '--'}
          {diskPct !== null && (
            <span className={diskPct > 80 ? 'text-red-400' : diskPct > 60 ? 'text-amber-400' : 'text-emerald-400'}>
              {' '}{diskPct}%
            </span>
          )}
        </span>
      </div>

      <div className="h-3 w-px bg-border max-sm:hidden" />

      {/* Uptime */}
      <div className="flex max-sm:hidden items-center gap-1.5 text-muted-foreground" title="Uptime">
        <Activity size={12} />
        <span className="font-mono text-foreground">{sys.uptime || '--'}</span>
      </div>

      {/* Version - right aligned */}
      <div className="ml-auto text-muted-foreground max-sm:hidden">
        <span className="font-mono">{sys.version || ''}</span>
      </div>
    </div>
  );
}
