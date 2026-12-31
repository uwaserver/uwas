import type { ReactNode } from 'react';

interface CardProps {
  icon: ReactNode;
  label: string;
  value: string | number;
  sub?: string;
  trend?: { value: string; positive: boolean };
  className?: string;
}

export default function Card({ icon, label, value, sub, trend, className = '' }: CardProps) {
  return (
    <div className={`min-w-0 rounded-lg border border-border bg-card p-4 ${className}`}>
      <div className="flex items-center gap-2 text-muted-foreground">
        <p className="min-w-0 flex-1 truncate text-sm">{label}</p>
        {trend && (
          <span className={`text-xs font-medium ${trend.positive ? 'text-emerald-400' : 'text-red-400'}`}>
            {trend.positive ? '+' : ''}{trend.value}
          </span>
        )}
        <span className="shrink-0">{icon}</span>
      </div>
      <p className="mt-2 break-words text-xl font-semibold tracking-tight text-foreground">{value}</p>
      {sub && <p className="mt-1 text-xs text-muted-foreground">{sub}</p>}
    </div>
  );
}
