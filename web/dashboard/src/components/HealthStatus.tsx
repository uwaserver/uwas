import type { DomainHealth } from '@/lib/api';
import { healthTitle, healthWord, type HealthWord } from '@/lib/health';

const dotClass: Record<HealthWord, string> = {
  Up: 'bg-emerald-400',
  Error: 'bg-amber-400',
  Down: 'bg-red-400',
};
const textClass: Record<HealthWord, string> = {
  Up: 'text-emerald-400',
  Error: 'text-amber-400',
  Down: 'text-red-400',
};

export function HealthStatus({ health }: { health: Pick<DomainHealth, 'status' | 'code' | 'ms' | 'error' | 'note'> }) {
  const word = healthWord(health);
  return (
    <span className="flex items-center gap-1.5" title={healthTitle(health)}>
      <span className={`inline-block h-2 w-2 rounded-full ${dotClass[word]}`} />
      <span className={`text-xs font-medium ${textClass[word]}`}>
        {word}{word === 'Error' && health.code ? ` ${health.code}` : ''}
      </span>
      {health.ms > 0 && <span className="text-[10px] text-muted-foreground">{health.ms}ms</span>}
    </span>
  );
}
