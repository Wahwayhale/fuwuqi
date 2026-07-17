import { useEffect, useRef, useState } from 'react';

export function LogsPanel({ serviceId }: { serviceId: string }) {
  const [logs, setLogs] = useState<string>('');
  const [logPaused, setLogPaused] = useState(false);
  const logRef = useRef<HTMLPreElement>(null);
  const logEndRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!serviceId || logPaused) return;
    const token = localStorage.getItem('homeserv_token') || '';
    const evtSource = new EventSource(`/api/v1/services/${serviceId}/logs/stream?token=${encodeURIComponent(token)}`);

    evtSource.addEventListener('connected', () => {
      setLogs('');
    });
    evtSource.addEventListener('logs', (e) => {
      try {
        const data = JSON.parse(e.data) as string;
        setLogs(data);
      } catch {
        setLogs(e.data);
      }
    });
    evtSource.addEventListener('error', () => {
      // EventSource auto-reconnects; only log non-reconnect errors
      if (evtSource.readyState === EventSource.CLOSED) {
        setLogs(prev => prev + '\n[连接已断开]');
      }
    });

    return () => {
      evtSource.close();
    };
  }, [serviceId, logPaused]);

  // Auto-scroll to bottom when logs update
  useEffect(() => {
    if (logEndRef.current) {
      logEndRef.current.scrollIntoView({ behavior: 'smooth' });
    }
  }, [logs]);

  return (
    <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
      <div className="flex items-center justify-between mb-2">
        <h3 className="text-sm font-medium text-slate-400">日志（实时流式）</h3>
        <button
          onClick={() => setLogPaused(!logPaused)}
          className="px-2 py-0.5 text-xs text-slate-400 hover:text-white transition-colors"
        >
          {logPaused ? '▶ 继续' : '⏸ 暂停'}
        </button>
      </div>
      <pre ref={logRef} className="bg-slate-950 rounded-lg p-3 text-xs text-slate-300 overflow-auto max-h-96 font-mono">
        {logs || '等待日志...'}
        <div ref={logEndRef} />
      </pre>
    </div>
  );
}
