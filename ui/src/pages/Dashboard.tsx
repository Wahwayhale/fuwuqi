import useSWR from 'swr';
import { Link } from 'react-router-dom';
import { api, type Service, type HostResources, type RuntimeStatus, type AlertInfo, type EndpointInfo } from '../api/client';

export function DashboardPage() {
  const { data: services } = useSWR<Service[]>('/api/v1/services', () => api.services.list(), {
    refreshInterval: 5000,
  });
  const { data: resources } = useSWR<HostResources>('/api/v1/system/resources', () => api.system.resources(), {
    refreshInterval: 3000,
  });
  const { data: runtime } = useSWR<RuntimeStatus>('/api/v1/system/runtime/status', () => api.system.runtimeStatus());
  const { data: alerts } = useSWR<AlertInfo[]>('/api/v1/system/alerts', () => api.system.alerts(), { refreshInterval: 10000 });
  const { data: endpoints } = useSWR<EndpointInfo[]>('/api/v1/endpoints', () => api.endpoints.list());

  return (
    <div className="p-6 space-y-6">
      <div className="flex items-center justify-between">
        <h2 className="text-2xl font-bold text-white">总览</h2>
        <Link to="/deploy" className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm font-medium transition-colors">
          + 部署新服务
        </Link>
      </div>

      {/* Alerts */}
      {alerts && alerts.length > 0 && (
        <div className="bg-red-500/10 border border-red-500/30 rounded-xl p-4">
          <div className="flex items-center justify-between mb-2">
            <h3 className="text-sm font-medium text-red-400">⚠ 告警 ({alerts.length})</h3>
            <Link to="/alerts" className="text-xs text-red-400 hover:underline">查看全部 →</Link>
          </div>
          <div className="space-y-1">
            {alerts.slice(0, 3).map((a) => (
              <div key={a.id} className="flex items-center gap-2 text-sm">
                <span className={`w-1.5 h-1.5 rounded-full ${a.level === 'critical' ? 'bg-red-500' : 'bg-yellow-500'}`} />
                <span className="text-slate-300 truncate">{a.message}</span>
                <span className="text-xs text-slate-600 ml-auto">{new Date(a.created_at).toLocaleString()}</span>
              </div>
            ))}
          </div>
        </div>
      )}

      <div className="grid grid-cols-3 gap-4">
        <ResourceCard
          title="CPU"
          value={resources ? `${resources.cpu_percent.toFixed(1)}%` : '--'}
          percent={resources?.cpu_percent || 0}
          color="blue"
        />
        <ResourceCard
          title="内存"
          value={resources ? `${resources.memory_used_mb} / ${resources.memory_total_mb} MB` : '--'}
          percent={resources?.memory_percent || 0}
          color="green"
        />
        <ResourceCard
          title="磁盘"
          value={resources ? `${resources.disk_used_gb.toFixed(1)} / ${resources.disk_total_gb.toFixed(1)} GB` : '--'}
          percent={resources?.disk_percent || 0}
          color="purple"
        />
      </div>

      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <h3 className="text-sm font-medium text-slate-400 mb-3">运行时状态</h3>
        <div className="flex gap-6">
          <StatusBadge label="WSL2" ok={runtime?.wsl2_installed} />
          <StatusBadge label="Containerd" ok={runtime?.containerd_ready} />
          <StatusBadge label="Traefik" ok={runtime?.traefik_ready} />
        </div>
        {runtime && (!runtime.wsl2_installed || !runtime.containerd_ready || !runtime.traefik_ready) && (
          <Link
            to="/environment"
            className="mt-3 inline-block px-4 py-2 bg-amber-600 hover:bg-amber-700 text-white rounded-lg text-sm transition-colors"
          >
            🔍 检测并安装缺失组件
          </Link>
        )}
      </div>

      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <h3 className="text-sm font-medium text-slate-400 mb-3">服务列表</h3>
        {services && services.length > 0 ? (
          <div className="space-y-2">
            {services.map((svc) => {
              const ep = endpoints?.find(e => e.service_id === svc.id);
              return (
                <Link
                  key={svc.id}
                  to={`/service/${svc.id}`}
                  className="flex items-center justify-between p-3 bg-slate-800 rounded-lg hover:bg-slate-700 transition-colors"
                >
                  <div className="flex items-center gap-3">
                    <StatusDot status={svc.status} />
                    <div>
                      <p className="text-sm font-medium text-white">{svc.name}</p>
                      <p className="text-xs text-slate-500">
                        {svc.project_type} · 端口 {svc.port}
                        {ep && ep.domain && <span className="text-blue-400"> · {ep.domain}</span>}
                      </p>
                    </div>
                  </div>
                  <span className="text-xs text-slate-500">{svc.status}</span>
                </Link>
              );
            })}
          </div>
        ) : (
          <div className="text-center py-8">
            <p className="text-slate-500">还没有部署任何服务</p>
            <Link to="/deploy" className="text-blue-400 text-sm hover:underline mt-2 inline-block">
              部署第一个服务 →
            </Link>
          </div>
        )}
      </div>
    </div>
  );
}

function ResourceCard({ title, value, percent, color }: { title: string; value: string; percent: number; color: string }) {
  const colors: Record<string, string> = {
    blue: 'bg-blue-500',
    green: 'bg-green-500',
    purple: 'bg-purple-500',
  };
  return (
    <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
      <p className="text-sm text-slate-400 mb-1">{title}</p>
      <p className="text-xl font-bold text-white mb-2">{value}</p>
      <div className="h-1.5 bg-slate-800 rounded-full overflow-hidden">
        <div
          className={`h-full ${colors[color]} rounded-full transition-all`}
          style={{ width: `${Math.min(percent, 100)}%` }}
        />
      </div>
    </div>
  );
}

function StatusBadge({ label, ok }: { label: string; ok?: boolean }) {
  return (
    <div className="flex items-center gap-2">
      <div className={`w-2.5 h-2.5 rounded-full ${ok ? 'bg-green-500' : 'bg-slate-600'}`} />
      <span className="text-sm text-slate-300">{label}</span>
      <span className={`text-xs ${ok ? 'text-green-400' : 'text-slate-500'}`}>
        {ok ? '就绪' : '未安装'}
      </span>
    </div>
  );
}

function StatusDot({ status }: { status: string }) {
  const color: Record<string, string> = {
    running: 'bg-green-500',
    deploying: 'bg-yellow-500 animate-pulse',
    stopped: 'bg-slate-500',
    error: 'bg-red-500',
    crashed: 'bg-red-500',
  };
  return <div className={`w-2.5 h-2.5 rounded-full ${color[status] || 'bg-slate-500'}`} />;
}
