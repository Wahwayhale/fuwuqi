import { useState, useEffect, useRef } from 'react';
import useSWR from 'swr';
import { useParams } from 'react-router-dom';
import { api, type Service, type EnvVar } from '../api/client';

export function ServiceDetailPage() {
  const { id } = useParams<{ id: string }>();
  const { data: service, mutate } = useSWR<Service>(
    id ? `/api/v1/services/${id}` : null,
    () => api.services.get(id!)
  );
  const { data: stats } = useSWR(
    id ? `/api/v1/services/${id}/stats` : null,
    () => api.services.stats(id!),
    { refreshInterval: 3000 }
  );

  // --- SSE Log Streaming (F3) ---
  const [logs, setLogs] = useState<string>('');
  const [logPaused, setLogPaused] = useState(false);
  const logRef = useRef<HTMLPreElement>(null);
  const logEndRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!id || logPaused) return;
    const token = localStorage.getItem('homeserv_token') || '';
    const evtSource = new EventSource(`/api/v1/services/${id}/logs/stream?token=${encodeURIComponent(token)}`);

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
    evtSource.addEventListener('error', (e) => {
      // EventSource auto-reconnects; only log non-reconnect errors
      if (evtSource.readyState === EventSource.CLOSED) {
        setLogs(prev => prev + '\n[连接已断开]');
      }
    });

    return () => {
      evtSource.close();
    };
  }, [id, logPaused]);

  // Auto-scroll to bottom when logs update
  useEffect(() => {
    if (logEndRef.current) {
      logEndRef.current.scrollIntoView({ behavior: 'smooth' });
    }
  }, [logs]);

  // --- Environment Variables (F2) ---
  const { data: envVars, mutate: mutateEnv } = useSWR<EnvVar[]>(
    id ? `/api/v1/services/${id}/env` : null,
    () => api.services.env.list(id!)
  );
  const [editingEnv, setEditingEnv] = useState<EnvVar | null>(null);
  const [showEnvEditor, setShowEnvEditor] = useState(false);

  const handleSaveEnv = async (key: string, value: string, isSecret: boolean) => {
    if (!id) return;
    try {
      if (editingEnv) {
        await api.services.env.update(id, editingEnv.id, { key, value, is_secret: isSecret });
      } else {
        await api.services.env.create(id, { key, value, is_secret: isSecret });
      }
      mutateEnv();
      setShowEnvEditor(false);
      setEditingEnv(null);
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleDeleteEnv = async (varId: string) => {
    if (!id || !confirm('确定删除此环境变量？')) return;
    try {
      await api.services.env.delete(id, varId);
      mutateEnv();
    } catch (err: any) {
      alert(err.message);
    }
  };

  // --- Edit Service (F1) ---
  const [showEdit, setShowEdit] = useState(false);

  const handleSaveEdit = async (data: Partial<Service>) => {
    if (!id) return;
    try {
      const result = await api.services.update(id, data);
      mutate();
      setShowEdit(false);
      if (result.need_restart) {
        alert('配置已更新，资源变更需重启服务才能生效');
      }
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
        window.location.href = '/';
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
    <div className="p-6 space-y-6">
      {/* Header */}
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
          <button onClick={() => setShowEdit(true)} className="px-3 py-1.5 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors">
            编辑
          </button>
          <button onClick={() => handleAction('delete')} className="px-3 py-1.5 bg-red-600 hover:bg-red-700 text-white rounded-lg text-sm transition-colors">
            删除
          </button>
        </div>
      </div>

      {/* Info Cards */}
      <div className="grid grid-cols-4 gap-4">
        <InfoCard label="类型" value={service.project_type} />
        <InfoCard label="版本" value={service.runtime_version} />
        <InfoCard label="端口" value={String(service.port)} />
        <InfoCard label="内存限制" value={`${service.memory_limit_mb} MB`} />
      </div>
      <div className="grid grid-cols-4 gap-4">
        <InfoCard label="CPU 限制" value={`${service.cpu_limit || 1} 核`} />
        <InfoCard label="磁盘限制" value={`${service.disk_limit_gb || 5} GB`} />
        <InfoCard label="自动重启" value={service.auto_restart ? '开启' : '关闭'} />
        <InfoCard label="重启次数" value={String(service.restart_count || 0)} />
      </div>

      {/* Resource Usage */}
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

      {/* Environment Variables (F2) */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <div className="flex items-center justify-between mb-3">
          <h3 className="text-sm font-medium text-slate-400">环境变量</h3>
          <button
            onClick={() => { setEditingEnv(null); setShowEnvEditor(true); }}
            className="px-3 py-1 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-xs transition-colors"
          >
            + 添加
          </button>
        </div>
        {envVars && envVars.length > 0 ? (
          <div className="space-y-2">
            {envVars.map((v) => (
              <div key={v.id} className="flex items-center justify-between p-2 bg-slate-800 rounded-lg">
                <div className="flex items-center gap-2 flex-1 min-w-0">
                  <code className="text-sm text-blue-400 font-mono">{v.key}</code>
                  {v.is_secret && <span className="text-xs text-amber-400">🔒</span>}
                  <span className="text-slate-600">=</span>
                  <code className="text-sm text-slate-300 font-mono truncate">{v.value}</code>
                </div>
                <div className="flex gap-1 ml-2">
                  <button
                    onClick={() => { setEditingEnv(v); setShowEnvEditor(true); }}
                    className="px-2 py-0.5 text-xs text-slate-400 hover:text-white transition-colors"
                  >
                    编辑
                  </button>
                  <button
                    onClick={() => handleDeleteEnv(v.id)}
                    className="px-2 py-0.5 text-xs text-red-400 hover:text-red-300 transition-colors"
                  >
                    删除
                  </button>
                </div>
              </div>
            ))}
          </div>
        ) : (
          <p className="text-sm text-slate-500 text-center py-4">暂无环境变量</p>
        )}
        {showEnvEditor && (
          <EnvVarEditor
            envVar={editingEnv}
            onSave={handleSaveEnv}
            onCancel={() => { setShowEnvEditor(false); setEditingEnv(null); }}
          />
        )}
      </div>

      {/* Logs (F3 - SSE Streaming) */}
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

// --- Edit Service Dialog (F1) ---

function EditServiceDialog({ service, onSave, onCancel }: {
  service: Service;
  onSave: (data: Partial<Service>) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(service.name);
  const [memoryMB, setMemoryMB] = useState(service.memory_limit_mb);
  const [diskGB, setDiskGB] = useState(service.disk_limit_gb || 5);
  const [cpuLimit, setCpuLimit] = useState(service.cpu_limit || 1);
  const [port, setPort] = useState(service.port);
  const [autoRestart, setAutoRestart] = useState(service.auto_restart ?? true);

  return (
    <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50" onClick={onCancel}>
      <div className="bg-slate-900 rounded-xl border border-slate-700 p-6 w-full max-w-md space-y-4" onClick={e => e.stopPropagation()}>
        <h3 className="text-lg font-medium text-white">编辑服务配置</h3>

        <div>
          <label className="block text-sm text-slate-400 mb-1">服务名称</label>
          <input
            type="text"
            value={name}
            onChange={e => setName(e.target.value)}
            className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
          />
        </div>

        <div className="grid grid-cols-2 gap-4">
          <div>
            <label className="block text-sm text-slate-400 mb-1">内存 (MB)</label>
            <input
              type="number"
              value={memoryMB}
              onChange={e => setMemoryMB(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">磁盘 (GB)</label>
            <input
              type="number"
              value={diskGB}
              onChange={e => setDiskGB(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">CPU 核数</label>
            <input
              type="number"
              step="0.5"
              value={cpuLimit}
              onChange={e => setCpuLimit(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">端口</label>
            <input
              type="number"
              value={port}
              onChange={e => setPort(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
        </div>

        <div className="flex items-center gap-2">
          <input
            type="checkbox"
            id="autoRestart"
            checked={autoRestart}
            onChange={e => setAutoRestart(e.target.checked)}
            className="w-4 h-4 accent-blue-600"
          />
          <label htmlFor="autoRestart" className="text-sm text-slate-300">异常自动重启（最多3次）</label>
        </div>

        <div className="bg-amber-500/10 border border-amber-500/30 rounded-lg p-2">
          <p className="text-xs text-amber-400">⚠ 修改内存、CPU 或端口后需重启服务生效</p>
        </div>

        <div className="flex gap-2 justify-end">
          <button onClick={onCancel} className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors">
            取消
          </button>
          <button
            onClick={() => onSave({ name, memory_limit_mb: memoryMB, disk_limit_gb: diskGB, cpu_limit: cpuLimit, port, auto_restart: autoRestart })}
            className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
          >
            保存
          </button>
        </div>
      </div>
    </div>
  );
}

// --- Environment Variable Editor (F2) ---

function EnvVarEditor({ envVar, onSave, onCancel }: {
  envVar: EnvVar | null;
  onSave: (key: string, value: string, isSecret: boolean) => void;
  onCancel: () => void;
}) {
  const [key, setKey] = useState(envVar?.key || '');
  const [value, setValue] = useState('');
  const [isSecret, setIsSecret] = useState(envVar?.is_secret || false);

  return (
    <div className="mt-3 p-3 bg-slate-800 rounded-lg space-y-3">
      <h4 className="text-sm font-medium text-white">{envVar ? '编辑环境变量' : '添加环境变量'}</h4>
      <div>
        <label className="block text-xs text-slate-400 mb-1">变量名</label>
        <input
          type="text"
          value={key}
          onChange={e => setKey(e.target.value)}
          placeholder="DATABASE_URL"
          className="w-full px-2 py-1.5 bg-slate-900 border border-slate-700 rounded text-white text-sm font-mono focus:outline-none focus:border-blue-500"
        />
      </div>
      <div>
        <label className="block text-xs text-slate-400 mb-1">
          值 {envVar?.is_secret && <span className="text-amber-400">（当前已隐藏，留空则不修改）</span>}
        </label>
        <input
          type={isSecret ? 'password' : 'text'}
          value={value}
          onChange={e => setValue(e.target.value)}
          placeholder={envVar?.is_secret ? '******（留空不修改）' : 'postgresql://...'}
          className="w-full px-2 py-1.5 bg-slate-900 border border-slate-700 rounded text-white text-sm font-mono focus:outline-none focus:border-blue-500"
        />
      </div>
      <div className="flex items-center gap-2">
        <input
          type="checkbox"
          id="isSecret"
          checked={isSecret}
          onChange={e => setIsSecret(e.target.checked)}
          className="w-4 h-4 accent-blue-600"
        />
        <label htmlFor="isSecret" className="text-xs text-slate-300">敏感变量（显示时脱敏）</label>
      </div>
      <div className="flex gap-2 justify-end">
        <button onClick={onCancel} className="px-3 py-1 text-xs text-slate-400 hover:text-white transition-colors">
          取消
        </button>
        <button
          onClick={() => {
            if (!key) { alert('请输入变量名'); return; }
            if (!envVar && !value) { alert('请输入变量值'); return; }
            onSave(key, value, isSecret);
          }}
          className="px-3 py-1 text-xs bg-blue-600 hover:bg-blue-700 text-white rounded transition-colors"
        >
          保存
        </button>
      </div>
    </div>
  );
}

// --- Info Card ---

function InfoCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
      <p className="text-sm text-slate-400">{label}</p>
      <p className="text-lg font-medium text-white">{value}</p>
    </div>
  );
}
