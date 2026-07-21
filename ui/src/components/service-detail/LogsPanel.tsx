import { useCallback, useEffect, useRef, useState } from 'react';
import { api, type ServiceLogItem } from '../../api/client';

type LogView = 'live' | 'history';

export function LogsPanel({ serviceId }: { serviceId: string }) {
  const [view, setView] = useState<LogView>('live');
  const [liveLogs, setLiveLogs] = useState('');
  const [logPaused, setLogPaused] = useState(false);
  const [search, setSearch] = useState('');
  const [debouncedSearch, setDebouncedSearch] = useState('');
  const [history, setHistory] = useState<ServiceLogItem[]>([]);
  const [nextBeforeId, setNextBeforeId] = useState(0);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [historyError, setHistoryError] = useState('');
  const logEndRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedSearch(search.trim()), 300);
    return () => window.clearTimeout(timer);
  }, [search]);

  useEffect(() => {
    if (!serviceId || logPaused || view !== 'live') return;
    const token = localStorage.getItem('homeserv_token') || '';
    const evtSource = new EventSource(`/api/v1/services/${serviceId}/logs/stream?token=${encodeURIComponent(token)}`);

    evtSource.addEventListener('connected', () => setLiveLogs(''));
    evtSource.addEventListener('logs', event => {
      try {
        setLiveLogs(JSON.parse(event.data) as string);
      } catch {
        setLiveLogs(event.data);
      }
    });
    evtSource.addEventListener('error', () => {
      if (evtSource.readyState === EventSource.CLOSED) {
        setLiveLogs(previous => `${previous}\n[连接已断开]`);
      }
    });

    return () => evtSource.close();
  }, [serviceId, logPaused, view]);

  const loadHistory = useCallback(async (beforeId?: number) => {
    if (!serviceId) return;
    setLoading(true);
    setHistoryError('');
    try {
      const page = await api.services.logHistory(serviceId, {
        query: debouncedSearch,
        limit: 200,
        beforeId,
      });
      setHistory(previous => beforeId ? [...page.items, ...previous] : page.items);
      setNextBeforeId(page.next_before_id);
      setHasMore(page.has_more);
    } catch (error: any) {
      setHistoryError(error.message || '加载日志失败');
    } finally {
      setLoading(false);
    }
  }, [debouncedSearch, serviceId]);

  useEffect(() => {
    if (view === 'history') void loadHistory();
  }, [loadHistory, view]);

  useEffect(() => {
    if (view === 'live' && logEndRef.current) {
      logEndRef.current.scrollIntoView({ behavior: 'smooth' });
    }
  }, [liveLogs, view]);

  return (
    <section className="rounded-xl border border-slate-800 bg-slate-900 p-4">
      <div className="mb-3 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <h3 className="text-sm font-medium text-slate-300">服务日志</h3>
        <div className="grid w-full grid-cols-2 rounded-lg border border-slate-700 bg-slate-800 p-1 sm:w-52">
          {(['live', 'history'] as const).map(mode => (
            <button
              key={mode}
              type="button"
              onClick={() => setView(mode)}
              className={`px-3 py-1 text-xs font-medium transition-colors ${
                view === mode ? 'rounded-md bg-blue-600 text-white' : 'text-slate-400 hover:text-white'
              }`}
            >
              {mode === 'live' ? '实时' : '历史'}
            </button>
          ))}
        </div>
      </div>

      {view === 'live' ? (
        <>
          <div className="mb-2 flex justify-end">
            <button
              type="button"
              onClick={() => setLogPaused(!logPaused)}
              className="px-2 py-0.5 text-xs text-slate-400 transition-colors hover:text-white"
            >
              {logPaused ? '继续' : '暂停'}
            </button>
          </div>
          <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-slate-950 p-3 font-mono text-xs text-slate-300">
            {liveLogs || (logPaused ? '实时日志已暂停' : '等待日志...')}
            <div ref={logEndRef} />
          </pre>
        </>
      ) : (
        <div className="space-y-3">
          <div className="flex gap-2">
            <input
              type="search"
              value={search}
              onChange={event => setSearch(event.target.value)}
              placeholder="搜索日志"
              maxLength={256}
              className="min-w-0 flex-1 rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-sm text-white placeholder:text-slate-500 focus:border-blue-500 focus:outline-none"
            />
            <button
              type="button"
              title="刷新历史日志"
              onClick={() => void loadHistory()}
              disabled={loading}
              className="h-10 w-10 shrink-0 rounded-lg border border-slate-700 bg-slate-800 text-lg text-slate-300 transition-colors hover:bg-slate-700 disabled:opacity-50"
            >
              ↻
            </button>
          </div>

          {historyError && <p className="text-sm text-red-400">{historyError}</p>}
          <div className="max-h-96 overflow-auto rounded-lg bg-slate-950 p-3 font-mono text-xs">
            {history.length === 0 && !loading ? (
              <p className="text-slate-500">没有匹配的日志</p>
            ) : (
              <div className="space-y-1">
                {history.map(item => (
                  <div key={item.id} className="grid grid-cols-[10rem_minmax(0,1fr)] gap-3 text-slate-300">
                    <time className="text-slate-600" dateTime={item.logged_at}>
                      {new Date(item.logged_at).toLocaleString()}
                    </time>
                    <span className="whitespace-pre-wrap break-words">{item.message}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
          {hasMore && (
            <button
              type="button"
              onClick={() => void loadHistory(nextBeforeId)}
              disabled={loading}
              className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-sm text-slate-300 transition-colors hover:bg-slate-700 disabled:opacity-50"
            >
              {loading ? '加载中...' : '加载更早日志'}
            </button>
          )}
        </div>
      )}
    </section>
  );
}
