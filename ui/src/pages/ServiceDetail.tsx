import { useState } from 'react';
import useSWR from 'swr';
import { useParams, useNavigate } from 'react-router-dom';
import { api, type Service } from '../api/client';
import { InfoCard } from '../components/service-detail/InfoCard';
import { EditServiceDialog } from '../components/service-detail/EditServiceDialog';
import { RevisionsSection } from '../components/service-detail/RevisionsSection';
import { EndpointsPanel } from '../components/service-detail/EndpointsPanel';
import { WebhookPanel } from '../components/service-detail/WebhookPanel';
import { EnvVarsPanel } from '../components/service-detail/EnvVarsPanel';
import { LogsPanel } from '../components/service-detail/LogsPanel';

export function ServiceDetailPage() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const { data: service, mutate } = useSWR<Service>(
    id ? `/api/v1/services/${id}` : null,
    () => api.services.get(id!)
  );
  const { data: stats } = useSWR(
    id ? `/api/v1/services/${id}/stats` : null,
    () => api.services.stats(id!),
    { refreshInterval: 3000 }
  );

  // --- Edit Service (F1) ---
  const [showEdit, setShowEdit] = useState(false);

  const handleSaveEdit = async (data: Partial<Service>) => {
    if (!id) return;
    try {
      await api.services.update(id, data);
      mutate();
      setShowEdit(false);
    } catch (err: any) {
      alert(err.message);
    }
  };

  // --- Service Actions ---
  const handleAction = async (action: 'start' | 'stop' | 'restart' | 'delete') => {
    try {
      if (action === 'delete') {
        if (!confirm('确定删除此服务？此操作不可恢复。')) return;
        await api.services.delete(id!);
        navigate('/');
        return;
      }
      await api.services[action](id!);
      mutate();
    } catch (err: any) {
      alert(err.message);
    }
  };

  if (!service) {
    return <div className="p-6 text-slate-500">加载中...</div>;
  }

  const statusColors: Record<string, string> = {
    running: 'bg-green-500 text-green-400',
    deploying: 'bg-yellow-500 text-yellow-400',
    stopped: 'bg-slate-500 text-slate-400',
    error: 'bg-red-500 text-red-400',
    crashed: 'bg-red-500 text-red-400',
  };

  return (
    <div className="space-y-6 p-4 sm:p-6">
      {/* Header */}
      <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex min-w-0 items-center gap-3">
          <h2 className="min-w-0 break-words text-xl font-bold text-white sm:text-2xl">{service.name}</h2>
          <span className={`shrink-0 rounded-full px-2 py-0.5 text-xs font-medium ${statusColors[service.status] || 'bg-slate-600 text-slate-400'}`}>
            {service.status}
          </span>
        </div>
        <div className="flex flex-wrap gap-2">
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
          <button onClick={() => setShowEdit(true)} className="px-3 py-1.5 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors">
            编辑
          </button>
          <button onClick={() => handleAction('delete')} className="px-3 py-1.5 bg-red-600 hover:bg-red-700 text-white rounded-lg text-sm transition-colors">
            删除
          </button>
        </div>
      </div>

      {/* Info Cards */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4 lg:gap-4">
        <InfoCard label="类型" value={service.project_type} />
        <InfoCard label="版本" value={service.runtime_version} />
        <InfoCard label="端口" value={String(service.port)} />
        <InfoCard label="内存限制" value={`${service.memory_limit_mb} MB`} />
      </div>
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4 lg:gap-4">
        <InfoCard label="CPU 限制" value={`${service.cpu_limit || 1} 核`} />
        <InfoCard label="磁盘限制" value={`${service.disk_limit_gb || 5} GB`} />
        <InfoCard label="自动重启" value={service.auto_restart ? '开启' : '关闭'} />
        <InfoCard label="重启次数" value={String(service.restart_count || 0)} />
      </div>

      {/* Resource Usage */}
      {stats && (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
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

      <RevisionsSection serviceId={service.id} onRollbackSettled={mutate} />
      <EndpointsPanel serviceId={service.id} />
      <WebhookPanel service={service} onSaved={mutate} />
      <EnvVarsPanel serviceId={service.id} />
      <LogsPanel serviceId={service.id} />

      {/* Edit Dialog (F1) */}
      {showEdit && (
        <EditServiceDialog
          service={service}
          onSave={handleSaveEdit}
          onCancel={() => setShowEdit(false)}
        />
      )}
    </div>
  );
}
