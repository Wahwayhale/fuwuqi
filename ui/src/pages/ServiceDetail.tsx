import useSWR from 'swr';
import { useParams } from 'react-router-dom';
import { api, type Service } from '../api/client';

export function ServiceDetailPage() {
  const { id } = useParams<{ id: string }>();
  const { data: service, mutate } = useSWR<Service>(
    id ? `/api/v1/services/${id}` : null,
    () => api.services.get(id!)
  );
  const { data: logs } = useSWR(
    id ? `/api/v1/services/${id}/logs` : null,
    () => api.services.logs(id!),
    { refreshInterval: 3000 }
  );
  const { data: stats } = useSWR(
    id ? `/api/v1/services/${id}/stats` : null,
    () => api.services.stats(id!),
    { refreshInterval: 3000 }
  );

  if (!service) {
    return <div className="p-6 text-slate-500">加载中...</div>;
  }

  const handleAction = async (action: 'start' | 'stop' | 'restart' | 'delete') => {
    try {
      if (action === 'delete') {
        if (!confirm('确定删除此服务？此操作不可恢复。')) return;
        await api.services.delete(id!);
        window.location.href = '/';
        return;
      }
      await api.services[action](id!);
      mutate();
    } catch (err: any) {
      alert(err.message);
    }
  };

  const statusColors: Record<string, string> = {
    running: 'bg-green-500 text-green-400',
    deploying: 'bg-yellow-500 text-yellow-400',
    stopped: 'bg-slate-500 text-slate-400',
    error: 'bg-red-500 text-red-400',
    crashed: 'bg-red-500 text-red-400',
  };

  return (
    <div className="p-6 space-y-6">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-3">
          <h2 className="text-2xl font-bold text-white">{service.name}</h2>
          <span className={`px-2 py-0.5 rounded-full text-xs font-medium ${statusColors[service.status] || 'bg-slate-600 text-slate-400'}`}>
            {service.status}
          </span>
        </div>
        <div className="flex gap-2">
          {service.status === 'running' && (
            <>
              <button onClick={() => handleAction('restart')} className="px-3 py-1.5 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors">
                重启
              </button>
              <button onClick={() => handleAction('stop')} className="px-3 py-1.5 bg-yellow-600 hover:bg-yellow-700 text-white rounded-lg text-sm transition-colors">
                停止
              </button>
            </>
          )}
          {service.status === 'stopped' && (
            <button onClick={() => handleAction('start')} className="px-3 py-1.5 bg-green-600 hover:bg-green-700 text-white rounded-lg text-sm transition-colors">
              启动
            </button>
          )}
          <button onClick={() => handleAction('delete')} className="px-3 py-1.5 bg-red-600 hover:bg-red-700 text-white rounded-lg text-sm transition-colors">
            删除
          </button>
        </div>
      </div>

      <div className="grid grid-cols-4 gap-4">
        <InfoCard label="类型" value={service.project_type} />
        <InfoCard label="版本" value={service.runtime_version} />
        <InfoCard label="端口" value={String(service.port)} />
        <InfoCard label="内存限制" value={`${service.memory_limit_mb} MB`} />
      </div>

      {stats && (
        <div className="grid grid-cols-2 gap-4">
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
            <p className="text-sm text-slate-400">CPU 使用</p>
            <p className="text-2xl font-bold text-white">{stats.cpu?.toFixed(1) || 0}%</p>
          </div>
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
            <p className="text-sm text-slate-400">内存使用</p>
            <p className="text-2xl font-bold text-white">{stats.memory?.toFixed(0) || 0} MB</p>
          </div>
        </div>
      )}

      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <h3 className="text-sm font-medium text-slate-400 mb-2">日志</h3>
        <pre className="bg-slate-950 rounded-lg p-3 text-xs text-slate-300 overflow-auto max-h-80 font-mono">
          {logs?.logs || '暂无日志'}
        </pre>
      </div>
    </div>
  );
}

function InfoCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
      <p className="text-sm text-slate-400">{label}</p>
      <p className="text-lg font-medium text-white">{value}</p>
    </div>
  );
}