import { Link } from 'react-router-dom';
import useSWR from 'swr';
import { api, type AlertInfo } from '../api/client';

export function AlertsPage() {
  const { data: alerts, mutate } = useSWR<AlertInfo[]>('/api/v1/system/alerts', () => api.system.alerts(), {
    refreshInterval: 10000,
  });

  const handleResolve = async (id: string) => {
    try {
      await api.system.resolveAlert(id);
      mutate();
    } catch (err: any) {
      alert(err.message);
    }
  };

  const levelColors: Record<string, string> = {
    critical: 'bg-red-500/20 text-red-400 border-red-500/30',
    warning: 'bg-yellow-500/20 text-yellow-400 border-yellow-500/30',
    info: 'bg-blue-500/20 text-blue-400 border-blue-500/30',
  };

  const levelLabels: Record<string, string> = {
    critical: '严重',
    warning: '警告',
    info: '信息',
  };

  return (
    <div className="p-6 max-w-3xl mx-auto">
      <h2 className="text-2xl font-bold text-white mb-6">告警面板</h2>

      {alerts && alerts.length > 0 ? (
        <div className="space-y-3">
          {alerts.map((a) => (
            <div
              key={a.id}
              className={`rounded-xl border p-4 ${levelColors[a.level] || levelColors.info}`}
            >
              <div className="flex items-start justify-between">
                <div className="flex-1">
                  <div className="flex items-center gap-2 mb-1">
                    <span className="text-xs font-bold px-2 py-0.5 rounded-full bg-slate-800 text-slate-300">
                      {levelLabels[a.level] || a.level}
                    </span>
                    {a.service_id && (
                      <Link to={`/service/${a.service_id}`} className="text-xs text-blue-400 hover:underline">
                        查看服务
                      </Link>
                    )}
                  </div>
                  <p className="text-sm text-slate-200">{a.message}</p>
                  <p className="text-xs text-slate-500 mt-1">{new Date(a.created_at).toLocaleString()}</p>
                </div>
                <button
                  onClick={() => handleResolve(a.id)}
                  className="ml-4 px-3 py-1 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-xs transition-colors shrink-0"
                >
                  解决
                </button>
              </div>
            </div>
          ))}
        </div>
      ) : (
        <div className="text-center py-12 bg-slate-900 rounded-xl border border-slate-800">
          <div className="text-4xl mb-3">✅</div>
          <p className="text-slate-400">暂无告警</p>
          <p className="text-sm text-slate-600 mt-1">系统运行正常</p>
        </div>
      )}
    </div>
  );
}
