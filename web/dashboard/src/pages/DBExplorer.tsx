import { useState, useEffect, useCallback, useRef } from 'react';
import {
  Database,
  Table2,
  Play,
  RefreshCw,
  ChevronRight,
  ChevronDown,
  Columns,
  Search,
  AlertCircle,
  CheckCircle2,
  Loader2,
  PenLine,
  AlertTriangle,
} from 'lucide-react';
import {
  fetchDatabases,
  fetchDBTables,
  fetchDBColumns,
  runDBQuery,
  runDBWrite,
  type DBInfo,
  type DBWriteResult,
} from '@/lib/api';
import { quoteIdent } from '@/lib/sql';

interface DBTable {
  name: string;
  rows: string;
  data_size: string;
  engine: string;
}

interface DBColumn {
  name: string;
  type: string;
  nullable: string;
  key: string;
  default: string;
  extra: string;
}

interface QueryResult {
  columns: string[];
  rows: unknown[][];
  count: number;
}

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

// Simple card component with header and content
function SimpleCard({ title, icon, children }: { title: string; icon: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="rounded-lg border border-border bg-card p-4 shadow-sm">
      <div className="flex items-center gap-2 mb-3 pb-2 border-b border-border">
        {icon}
        <h3 className="font-semibold text-card-foreground">{title}</h3>
      </div>
      {children}
    </div>
  );
}

export default function DBExplorer() {
  const [databases, setDatabases] = useState<DBInfo[]>([]);
  const [selectedDB, setSelectedDB] = useState<string>('');
  const [tables, setTables] = useState<DBTable[]>([]);
  const [selectedTable, setSelectedTable] = useState<string>('');
  const [columns, setColumns] = useState<DBColumn[]>([]);
  const [query, setQuery] = useState<string>('SELECT * FROM users LIMIT 10');
  const [queryResult, setQueryResult] = useState<QueryResult | null>(null);
  // Write mode (#183): one data or table statement, behind the PIN.
  const [mode, setMode] = useState<'read' | 'write'>('read');
  const [writeResult, setWriteResult] = useState<DBWriteResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string>('');
  const [success, setSuccess] = useState<string>('');
  const [expandedTables, setExpandedTables] = useState<Set<string>>(new Set());

  // Latest-wins guards for the selection-scoped loaders: switching database
  // or table while a fetch is in flight must discard the stale response —
  // otherwise the sidebar lists the previous database's tables (and "SELECT
  // *" generates queries from them) or the structure panel shows the
  // previous table's columns.
  const tablesSeqRef = useRef(0);
  const columnsSeqRef = useRef(0);
  // Same guard for the query runner: a query still in flight when the
  // database changes must not publish its rows under the new selection.
  const querySeqRef = useRef(0);

  const loadTables = useCallback(async (db: string) => {
    const seq = ++tablesSeqRef.current;
    try {
      setLoading(true);
      const tbls = (await fetchDBTables(db)) ?? [];
      if (tablesSeqRef.current !== seq) return; // superseded — do not commit
      setTables(tbls);
    } catch (err: unknown) {
      if (tablesSeqRef.current !== seq) return; // superseded — do not surface
      setError(errorMessage(err, 'Failed to load tables'));
    } finally {
      if (tablesSeqRef.current === seq) setLoading(false);
    }
  }, []);

  const loadColumns = useCallback(async (db: string, table: string) => {
    const seq = ++columnsSeqRef.current;
    setColumns([]); // the previous table's (F73203)
    try {
      const cols = (await fetchDBColumns(db, table)) ?? [];
      if (columnsSeqRef.current !== seq) return; // superseded — do not commit
      setColumns(cols);
    } catch (err: unknown) {
      if (columnsSeqRef.current !== seq) return; // superseded — do not surface
      setError(errorMessage(err, 'Failed to load columns'));
    }
  }, []);

  // Selecting a database loads its tables and clears the per-DB state, so the
  // user does not see results / column structure / status toasts from a
  // previously selected database.
  const selectDB = useCallback((db: string) => {
    setSelectedDB(db);
    querySeqRef.current++; // invalidate any query running against the previous DB
    columnsSeqRef.current++; // and any column load for its tables
    // Cleared here, not on arrival: a failed load would leave the previous
    // database's tables listed under this one (F73203).
    setTables([]);
    setSelectedTable('');
    setColumns([]);
    setQueryResult(null);
    setWriteResult(null);
    setSuccess('');
    setError('');
    if (db) {
      loadTables(db);
    } else {
      tablesSeqRef.current++;
      setLoading(false);
    }
  }, [loadTables]);

  // Refresh keeps the current selection and reads its tables again; an empty one,
  // or a database that is gone, gives way to the first (F73358).
  const loadDatabases = async () => {
    const tablesSeq = tablesSeqRef.current;
    try {
      setLoading(true);
      setError('');
      const list = (await fetchDatabases()) ?? [];
      setDatabases(list);
      if (tablesSeqRef.current !== tablesSeq) return; // another one was picked meanwhile
      if (list.some(d => d.name === selectedDB)) await loadTables(selectedDB);
      else selectDB(list[0]?.name ?? '');
    } catch (err: unknown) {
      setError(errorMessage(err, 'Failed to load databases'));
    } finally {
      setLoading(false);
    }
  };

  // Load databases on mount and select the first one.
  useEffect(() => {
    let cancelled = false;
    fetchDatabases()
      .then((dbs) => {
        if (cancelled) return;
        const list = dbs ?? [];
        setDatabases(list);
        if (list.length > 0) selectDB(list[0].name);
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(errorMessage(err, 'Failed to load databases'));
      });
    return () => { cancelled = true; };
  }, [selectDB]);

  const executeWrite = async () => {
    if (!selectedDB || !query.trim()) return;
    const seq = ++querySeqRef.current;
    let wrote = false;
    try {
      setLoading(true);
      setError('');
      setSuccess('');
      setQueryResult(null);
      const result = await runDBWrite(selectedDB, query);
      if (querySeqRef.current !== seq) return;
      setWriteResult(result);
      setSuccess(result.affected >= 0
        ? `${result.statement}: ${result.affected} row${result.affected === 1 ? '' : 's'} affected.`
        : `${result.statement} done.`);
      wrote = true;
    } catch (err: unknown) {
      if (querySeqRef.current !== seq) return;
      setError(errorMessage(err, 'Statement failed'));
      setWriteResult(null);
    } finally {
      if (querySeqRef.current === seq) setLoading(false);
    }
    // Tables may have been created, dropped or resized.
    if (wrote) loadTables(selectedDB);
  };

  const executeQuery = async () => {
    // Ctrl+Enter gets here while the button is disabled: a second press ran an
    // INSERT twice (F73698).
    if (!selectedDB || !query.trim() || loading) return;
    if (mode === 'write') return executeWrite();

    const seq = ++querySeqRef.current;
    try {
      setLoading(true);
      setError('');
      setSuccess('');
      setWriteResult(null);
      const result = await runDBQuery(selectedDB, query);
      if (querySeqRef.current !== seq) return; // database changed meanwhile — do not commit
      setQueryResult(result);
      setSuccess(`Query executed successfully. ${result.count} rows returned.`);
      // Auto-dismiss the green toast — without this it stayed forever and
      // could end up displayed alongside an error from a later failed query.
      window.setTimeout(() => setSuccess(s => s.startsWith('Query executed') ? '' : s), 4000);
    } catch (err: unknown) {
      if (querySeqRef.current !== seq) return; // superseded — do not surface
      setError(errorMessage(err, 'Query execution failed'));
      setQueryResult(null);
    } finally {
      // loadTables owns the flag once the database has changed
      if (querySeqRef.current === seq) setLoading(false);
    }
  };

  const toggleTableExpand = (tableName: string) => {
    const newExpanded = new Set(expandedTables);
    if (newExpanded.has(tableName)) {
      newExpanded.delete(tableName);
    } else {
      newExpanded.add(tableName);
    }
    setExpandedTables(newExpanded);
  };

  const selectTableForQuery = (tableName: string) => {
    setSelectedTable(tableName);
    // The previous table's rows, which also hide the structure panel (F73699).
    setQueryResult(null);
    setWriteResult(null);
    setSuccess('');
    setError('');
    if (selectedDB) loadColumns(selectedDB, tableName);
    setQuery(`SELECT * FROM ${quoteIdent(tableName)} LIMIT 100`);
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold flex items-center gap-2 text-foreground">
            <Database className="h-6 w-6" />
            Database Explorer
          </h1>
          <p className="text-muted-foreground mt-1">
            Browse tables, execute SQL queries, and explore your database structure
          </p>
        </div>
        <button
          onClick={loadDatabases}
          disabled={loading}
          className="inline-flex items-center gap-2 rounded-md border border-border bg-card px-4 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
        >
          <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
          Refresh
        </button>
      </div>

      {/* Alerts */}
      {error && (
        <div className="flex items-center gap-2 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <AlertCircle className="h-4 w-4" />
          <span>{error}</span>
        </div>
      )}
      {success && (
        <div className="flex items-center gap-2 rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400">
          <CheckCircle2 className="h-4 w-4" />
          <span>{success}</span>
        </div>
      )}

      <div className="grid grid-cols-12 gap-4">
        {/* Left Sidebar - Database & Tables */}
        <div className="col-span-3">
          <SimpleCard title="Database" icon={<Database className="h-4 w-4" />}>
            <select aria-label="Database"
              value={selectedDB}
              onChange={(e) => selectDB(e.target.value)}
              className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
            >
              <option value="">Select database</option>
              {databases.map((db) => (
                <option key={db.name} value={db.name}>
                  {db.name}
                </option>
              ))}
            </select>

            <div className="mt-4 space-y-1 max-h-96 overflow-y-auto">
              {tables.map((table) => (
                <div key={table.name}>
                  <button
                    onClick={() => toggleTableExpand(table.name)}
                    className={`w-full flex items-center gap-2 px-2 py-1.5 rounded text-sm hover:bg-accent transition-colors text-left ${
                      selectedTable === table.name ? 'bg-accent' : ''
                    }`}
                  >
                    {expandedTables.has(table.name) ? (
                      <ChevronDown className="h-3 w-3" />
                    ) : (
                      <ChevronRight className="h-3 w-3" />
                    )}
                    <Table2 className="h-4 w-4 text-blue-500" />
                    <span className="flex-1 truncate">{table.name}</span>
                    <span className="text-xs text-muted-foreground">{table.rows}</span>
                  </button>
                  {expandedTables.has(table.name) && (
                    <div className="ml-6 mt-1 space-y-1">
                      <button
                        onClick={() => selectTableForQuery(table.name)}
                        className="w-full flex items-center gap-2 px-2.5 py-1.5 rounded-md text-xs hover:bg-accent transition-colors text-left text-muted-foreground"
                      >
                        <Search className="h-3 w-3" />
                        SELECT *
                      </button>
                    </div>
                  )}
                </div>
              ))}
            </div>
          </SimpleCard>
        </div>

        {/* Main Content - Query Editor & Results */}
        <div className="col-span-9 space-y-4">
          {/* Query Editor */}
          <SimpleCard title="SQL Query" icon={<Play className="h-4 w-4" />}>
            <div className="mb-3 flex items-center gap-1 rounded-lg bg-background p-1 w-fit" role="tablist" aria-label="Explorer mode">
              <button
                role="tab"
                aria-selected={mode === 'read'}
                onClick={() => setMode('read')}
                className={`rounded-md px-3 py-1.5 text-xs font-medium transition ${mode === 'read' ? 'bg-primary text-primary-foreground shadow' : 'text-muted-foreground hover:text-foreground'}`}
              >
                Read
              </button>
              <button
                role="tab"
                aria-selected={mode === 'write'}
                onClick={() => setMode('write')}
                className={`flex items-center gap-1 rounded-md px-3 py-1.5 text-xs font-medium transition ${mode === 'write' ? 'bg-amber-600 text-white shadow' : 'text-muted-foreground hover:text-foreground'}`}
              >
                <PenLine className="h-3 w-3" /> Write
              </button>
            </div>
            {mode === 'write' && (
              <div className="mb-3 flex items-start gap-2 rounded-md bg-amber-500/10 px-3 py-2 text-xs text-amber-500">
                <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <span>
                  Runs one INSERT, UPDATE, DELETE, REPLACE, TRUNCATE, CREATE/ALTER/DROP/RENAME TABLE, CREATE/DROP INDEX or
                  OPTIMIZE/REPAIR/ANALYZE/CHECK TABLE statement on <strong>{selectedDB || 'the selected database'}</strong> as the
                  database administrator, after the admin PIN. Other databases, users, grants and server settings cannot be
                  changed here. There is no undo: export the database first.
                </span>
              </div>
            )}
            <textarea aria-label="SQL query"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                  e.preventDefault();
                  executeQuery();
                }
              }}
              placeholder="Enter SQL query..."
              className="w-full h-24 p-3 font-mono text-sm border border-border rounded-md resize-none focus:outline-none focus:ring-2 focus:ring-ring bg-background text-foreground"
              spellCheck={false}
            />
            <div className="flex justify-between items-center mt-3">
              <span className="text-xs text-muted-foreground">Ctrl+Enter to run</span>
              <button
                onClick={executeQuery}
                disabled={!selectedDB || !query.trim() || loading}
                className={`inline-flex items-center gap-2 rounded-md px-4 py-2 text-sm font-medium transition disabled:opacity-50 ${mode === 'write' ? 'bg-amber-600 text-white hover:bg-amber-700' : 'bg-primary text-primary-foreground hover:bg-primary/90'}`}
              >
                {loading ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                  <Play className="h-4 w-4" />
                )}
                {mode === 'write' ? 'Execute Write' : 'Execute Query'}
              </button>
            </div>
          </SimpleCard>

          {writeResult && writeResult.rows.length > 0 && (
            <SimpleCard title={`${writeResult.statement} output`} icon={<Table2 className="h-4 w-4" />}>
              <div className="overflow-auto max-h-96">
                <table className="w-full text-sm">
                  <tbody>
                    {writeResult.rows.map((row, rowIdx) => (
                      <tr key={rowIdx} className="border-b">
                        {row.map((cell, cellIdx) => (
                          <td key={cellIdx} className="px-3 py-2 font-mono text-xs">{cell}</td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </SimpleCard>
          )}

          {/* Results Table */}
          {queryResult && queryResult.count === 0 && (
            <SimpleCard title="Results (0 rows)" icon={<Table2 className="h-4 w-4" />}>
              <p className="py-6 text-center text-sm text-muted-foreground">
                Query executed successfully but returned no rows.
              </p>
            </SimpleCard>
          )}
          {queryResult && queryResult.count > 0 && (
            <SimpleCard title={`Results (${queryResult.count} rows)`} icon={<Table2 className="h-4 w-4" />}>
              <div className="overflow-auto max-h-96">
                <table className="w-full text-sm">
                  <thead className="bg-muted sticky top-0">
                    <tr>
                      {queryResult.columns.map((col, i) => (
                        <th
                          key={i}
                          className="px-3 py-2 text-left font-medium text-muted-foreground border-b"
                        >
                          {col}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {queryResult.rows.map((row, rowIdx) => (
                      <tr
                        key={rowIdx}
                        className="border-b hover:bg-accent/50 transition-colors"
                      >
                        {row.map((cell, cellIdx) => (
                          <td
                            key={cellIdx}
                            className="px-3 py-2 font-mono text-xs truncate max-w-xs"
                            title={String(cell)}
                          >
                            {cell === null ? (
                              <span className="text-muted-foreground italic">NULL</span>
                            ) : (
                              String(cell)
                            )}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </SimpleCard>
          )}

          {/* Table Structure */}
          {selectedTable && columns.length > 0 && !queryResult && (
            <SimpleCard title={`Table Structure: ${selectedTable}`} icon={<Columns className="h-4 w-4" />}>
              <div className="overflow-auto max-h-64">
                <table className="w-full text-sm">
                  <thead className="bg-muted">
                    <tr>
                      <th className="px-3 py-2 text-left font-medium">Column</th>
                      <th className="px-3 py-2 text-left font-medium">Type</th>
                      <th className="px-3 py-2 text-left font-medium">Nullable</th>
                      <th className="px-3 py-2 text-left font-medium">Key</th>
                      <th className="px-3 py-2 text-left font-medium">Default</th>
                      <th className="px-3 py-2 text-left font-medium">Extra</th>
                    </tr>
                  </thead>
                  <tbody>
                    {columns.map((col, idx) => (
                      <tr key={idx} className="border-b hover:bg-accent/50">
                        <td className="px-3 py-2 font-medium">{col.name}</td>
                        <td className="px-3 py-2 text-muted-foreground">{col.type}</td>
                        <td className="px-3 py-2">
                          <span className={`inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium ${
                            col.nullable === 'YES' ? 'bg-accent text-accent-foreground' : 'bg-primary text-primary-foreground'
                          }`}>
                            {col.nullable}
                          </span>
                        </td>
                        <td className="px-3 py-2">
                          {col.key && (
                            <span className="inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium text-amber-400 border-amber-500/30">
                              {col.key}
                            </span>
                          )}
                        </td>
                        <td className="px-3 py-2 text-muted-foreground">
                          {col.default || '-'}
                        </td>
                        <td className="px-3 py-2 text-muted-foreground">
                          {col.extra || '-'}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </SimpleCard>
          )}
        </div>
      </div>
    </div>
  );
}
