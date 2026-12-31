import { useState, useCallback, useMemo } from 'react';
import { useNavigate } from 'react-router';
import { AlertTriangle, RefreshCw, Network } from 'lucide-react';
import {
  ReactFlow,
  Background,
  Controls,
  type Node,
  type Edge,
  Position,
  MarkerType,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import {
  fetchDomains, fetchCerts, fetchDomainPHPInstances,
  type DomainData, type CertInfo, type DomainPHP,
} from '@/lib/api';
import { useLoadEffect } from '@/hooks/useLoadEffect';
import { useTheme } from '@/hooks/useTheme';

/* ------------------------------------------------------------------ */
/*  Graph builder                                                      */
/* ------------------------------------------------------------------ */

interface TopologyData {
  domains: DomainData[];
  certs: Record<string, CertInfo> | null; // null: not visible to this account
  phpMap: Record<string, DomainPHP>; // domain → php assignment
}

function buildGraph({ domains, certs, phpMap }: TopologyData) {
  const nodes: Node[] = [];
  const edges: Edge[] = [];

  const typeColors: Record<string, string> = {
    static: '#3b82f6',
    php: '#a855f7',
    proxy: '#f97316',
    app: '#22c55e',
    redirect: 'var(--color-muted-foreground)',
  };

  // ---- Internet node (left) ----
  nodes.push({
    id: 'internet',
    data: { label: 'Internet' },
    position: { x: 0, y: 250 },
    sourcePosition: Position.Right,
    targetPosition: Position.Left,
    style: {
      background: 'var(--color-border)', color: 'var(--color-foreground)', border: '2px solid var(--color-border)',
      borderRadius: '50%', width: 90, height: 90, display: 'flex',
      alignItems: 'center', justifyContent: 'center', fontWeight: 700, fontSize: '12px',
    },
  });

  // ---- UWAS Server node (center) ----
  nodes.push({
    id: 'server',
    data: { label: 'UWAS' },
    position: { x: 220, y: 230 },
    sourcePosition: Position.Right,
    targetPosition: Position.Left,
    style: {
      background: '#2563eb', color: '#fff', border: '2px solid #3b82f6',
      borderRadius: '12px', padding: '14px 28px', fontWeight: 700, fontSize: '16px',
    },
  });

  edges.push({
    id: 'internet-server',
    source: 'internet',
    target: 'server',
    animated: true,
    style: { stroke: '#2563eb', strokeWidth: 2 },
    markerEnd: { type: MarkerType.ArrowClosed, color: '#2563eb' },
    label: 'HTTP/S',
    labelStyle: { fill: 'var(--color-muted-foreground)', fontSize: 10 },
    labelBgStyle: { fill: 'var(--color-card)', fillOpacity: 0.8 },
  });

  // ---- PHP version nodes (shared, right side) ----
  const phpVersions = new Set<string>();
  for (const [, php] of Object.entries(phpMap)) {
    phpVersions.add(php.version);
  }
  const phpVersionArr = [...phpVersions];
  const phpStartY = Math.max(0, 250 - (phpVersionArr.length * 100) / 2);

  phpVersionArr.forEach((ver, i) => {
    nodes.push({
      id: `php-${ver}`,
      data: { label: `PHP ${ver}` },
      position: { x: 850, y: phpStartY + i * 100 },
      sourcePosition: Position.Right,
      targetPosition: Position.Left,
      style: {
        background: 'var(--color-card)', color: 'var(--color-purple-400)', border: '2px solid #a855f7',
        borderRadius: '10px', padding: '10px 20px', fontWeight: 700, fontSize: '13px',
      },
    });
  });

  // ---- Domain nodes ----
  const startY = Math.max(0, 250 - (domains.length * 80) / 2);

  domains.forEach((d, i) => {
    const domainId = `domain-${i}`;
    const yPos = startY + i * 80;
    const color = typeColors[d.type] ?? 'var(--color-muted-foreground)';
    const cert = certs?.[d.host];
    const php = phpMap[d.host];

    // Build badge line
    const badges: string[] = [];
    if (cert?.status === 'active') badges.push('🔒');
    else if (d.ssl === 'auto' && certs) badges.push('⏳');
    else if (d.ssl === 'off') badges.push('🔓');
    // We don't have WAF/cache from DomainData (list endpoint), so show type
    badges.push(d.type.toUpperCase());

    const label = `${d.host}\n${badges.join(' · ')}`;

    nodes.push({
      id: domainId,
      data: { label, host: d.host },
      position: { x: 500, y: yPos },
      sourcePosition: Position.Right,
      targetPosition: Position.Left,
      style: {
        background: 'var(--color-background)', color: 'var(--color-foreground)', border: `2px solid ${color}`,
        borderRadius: '8px', padding: '8px 14px', fontSize: '11px',
        whiteSpace: 'pre-line' as const, textAlign: 'center' as const,
        lineHeight: '1.4', cursor: 'pointer',
      },
    });

    // Server → Domain edge
    edges.push({
      id: `server-${domainId}`,
      source: 'server',
      target: domainId,
      style: { stroke: color },
      markerEnd: { type: MarkerType.ArrowClosed, color },
    });

    // Domain → PHP edge
    if (php) {
      edges.push({
        id: `${domainId}-php-${php.version}`,
        source: domainId,
        target: `php-${php.version}`,
        animated: php.running,
        style: { stroke: '#a855f7', strokeDasharray: php.running ? undefined : '5 5' },
        markerEnd: { type: MarkerType.ArrowClosed, color: '#a855f7' },
        label: php.running ? `${php.listen_addr}` : 'stopped',
        labelStyle: { fill: 'var(--color-muted-foreground)', fontSize: 9 },
        labelBgStyle: { fill: 'var(--color-card)', fillOpacity: 0.8 },
      });
    }

    // Domain → Proxy backend
    if (d.type === 'proxy') {
      const backendId = `backend-${i}`;
      nodes.push({
        id: backendId,
        data: { label: 'Upstream Backend' },
        position: { x: 850, y: yPos },
        sourcePosition: Position.Right,
        targetPosition: Position.Left,
        style: {
          background: 'var(--color-card)', color: 'var(--color-orange-400)', border: '1px dashed #f97316',
          borderRadius: '6px', padding: '6px 12px', fontSize: '10px',
        },
      });
      edges.push({
        id: `${domainId}-${backendId}`,
        source: domainId,
        target: backendId,
        animated: true,
        style: { stroke: '#f97316', strokeDasharray: '5 5' },
        markerEnd: { type: MarkerType.ArrowClosed, color: '#f97316' },
      });
    }

    // Domain → App process
    if (d.type === 'app') {
      const appId = `app-${i}`;
      nodes.push({
        id: appId,
        data: { label: 'App Process' },
        position: { x: 850, y: yPos },
        sourcePosition: Position.Right,
        targetPosition: Position.Left,
        style: {
          background: 'var(--color-card)', color: 'var(--color-green-400)', border: '2px solid #22c55e',
          borderRadius: '10px', padding: '8px 16px', fontSize: '10px',
          whiteSpace: 'pre-line' as const, textAlign: 'center' as const,
        },
      });
      edges.push({
        id: `${domainId}-${appId}`,
        source: domainId,
        target: appId,
        animated: true,
        style: { stroke: '#22c55e' },
        markerEnd: { type: MarkerType.ArrowClosed, color: '#22c55e' },
        label: 'reverse proxy',
        labelStyle: { fill: 'var(--color-muted-foreground)', fontSize: 9 },
        labelBgStyle: { fill: 'var(--color-card)', fillOpacity: 0.8 },
      });
    }
  });

  return { nodes, edges };
}

/* ------------------------------------------------------------------ */
/*  Component                                                          */
/* ------------------------------------------------------------------ */

export default function Topology() {
  const { theme } = useTheme();
  const navigate = useNavigate();
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [certs, setCerts] = useState<Record<string, CertInfo> | null>({});
  const [phpMap, setPhpMap] = useState<Record<string, DomainPHP>>({});
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const loadAll = useCallback(() => {
    // The certificate list is for admins only; everybody else still gets their
    // own domains, without a certificate badge (F73440).
    const certList = fetchCerts().catch((e: unknown) => {
      if (e instanceof Error && e.message === 'admin required') return null;
      throw e;
    });
    Promise.all([fetchDomains(), certList, fetchDomainPHPInstances()])
      .then(([d, c, p]) => {
        setDomains(d ?? []);
        setCerts(c && Object.fromEntries(c.map(cert => [cert.host, cert])));
        const pm: Record<string, DomainPHP> = {};
        for (const inst of (p ?? [])) pm[inst.domain] = inst;
        setPhpMap(pm);
        setError('');
      })
      .catch((e: unknown) => setError(e instanceof Error && e.message ? e.message : 'unknown error'))
      .finally(() => setLoading(false));
  }, []);

  useLoadEffect(loadAll);

  const initial = useMemo(
    () => buildGraph({ domains, certs, phpMap }),
    [domains, certs, phpMap],
  );
  // ReactFlow reads defaultNodes only when it mounts. Remount when the nodes
  // changed, and only then, so that dragged positions survive a Refresh that
  // brought nothing new (F73208).
  const graphKey = useMemo(() => JSON.stringify(initial.nodes.map(n => [n.id, n.data.label])), [initial]);

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">
        Loading topology...
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Topology</h1>
          <p className="text-sm text-muted-foreground">
            Click a domain node to open it. Drag nodes to rearrange.
          </p>
        </div>
        <button onClick={loadAll} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
          <RefreshCw size={16} /> Refresh
        </button>
      </div>

      {error && (
        <div className="flex items-center gap-2 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <AlertTriangle size={16} className="shrink-0" /> Failed to load the topology: {error}
        </div>
      )}

      {domains.length === 0 ? !error && (
        <div className="rounded-lg border border-dashed border-border bg-card px-6 py-16 text-center text-muted-foreground">
          <Network size={36} className="mx-auto mb-3 opacity-40" />
          <p className="text-sm font-medium text-card-foreground">No domains yet</p>
          <p className="mt-1 text-xs">Add a domain on the Domains page to see how requests flow through UWAS.</p>
        </div>
      ) : (
        <div className="h-[calc(100vh-12rem)] rounded-lg border border-border bg-card">
          <ReactFlow
            key={graphKey}
            // Its default puts the class `light` on the canvas, which switches the
            // panel's own colours to the light theme inside it.
            colorMode={theme}
            defaultNodes={initial.nodes}
            edges={initial.edges}
            onNodeClick={(_, node) => {
              const host = (node.data as { host?: string }).host;
              if (host) navigate(`/domains/${encodeURIComponent(host)}`);
            }}
            fitView
            proOptions={{ hideAttribution: true }}
            style={{ background: 'var(--color-card)' }}
          >
            <Background color="var(--color-border)" gap={20} />
            <Controls
              style={{ background: 'var(--color-card)', border: '1px solid var(--color-border)' }}
            />
          </ReactFlow>
        </div>
      )}

      {/* Legend */}
      <div className="flex flex-wrap items-center gap-4 text-xs text-muted-foreground">
        <span className="flex items-center gap-1.5"><span className="h-2.5 w-2.5 rounded-full bg-[#3b82f6]" /> Static</span>
        <span className="flex items-center gap-1.5"><span className="h-2.5 w-2.5 rounded-full bg-[#a855f7]" /> PHP</span>
        <span className="flex items-center gap-1.5"><span className="h-2.5 w-2.5 rounded-full bg-[#f97316]" /> Proxy</span>
        <span className="flex items-center gap-1.5"><span className="h-2.5 w-2.5 rounded-full bg-[#22c55e]" /> App</span>
        <span className="flex items-center gap-1.5"><span className="h-2.5 w-2.5 rounded-full bg-muted-foreground" /> Redirect</span>
        <span>🔒 SSL active</span>
        <span>⏳ SSL pending</span>
        <span>🔓 No SSL</span>
      </div>
    </div>
  );
}
