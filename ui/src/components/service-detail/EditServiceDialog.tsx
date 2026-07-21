import { useState } from 'react';
import { type Service } from '../../api/client';

export function EditServiceDialog({ service, onSave, onCancel }: {
  service: Service;
  onSave: (data: Partial<Service>) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(service.name);
  const [memoryMB, setMemoryMB] = useState(service.memory_limit_mb);
  const [cpuLimit, setCpuLimit] = useState(service.cpu_limit || 1);
  const [autoRestart, setAutoRestart] = useState(service.auto_restart ?? true);
  const [healthType, setHealthType] = useState<'tcp' | 'http'>(service.health_check_type || 'tcp');
  const [healthPath, setHealthPath] = useState(service.health_check_path || '/');
  const [expectedStatus, setExpectedStatus] = useState(service.health_check_expected_status || 200);
  const [timeoutSeconds, setTimeoutSeconds] = useState(service.health_check_timeout_seconds || 3);
  const [intervalSeconds, setIntervalSeconds] = useState(service.health_check_interval_seconds || 30);
  const [failureThreshold, setFailureThreshold] = useState(service.health_check_failure_threshold || 3);

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onClick={onCancel}>
      <div className="max-h-[calc(100dvh-2rem)] w-full max-w-xl space-y-4 overflow-y-auto rounded-xl border border-slate-700 bg-slate-900 p-4 sm:p-6" onClick={e => e.stopPropagation()}>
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

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <div>
            <label className="block text-sm text-slate-400 mb-1">内存 (MB)</label>
            <input
              type="number"
              min={64}
              max={32768}
              value={memoryMB}
              onChange={e => setMemoryMB(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">磁盘 (GB)</label>
            <input
              type="number"
              value={service.disk_limit_gb || 5}
              disabled
              className="w-full px-3 py-2 bg-slate-800/60 border border-slate-700 rounded-lg text-slate-500 cursor-not-allowed"
            />
            <p className="mt-1 text-xs text-slate-500">重新部署时可修改</p>
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">CPU 核数</label>
            <input
              type="number"
              step="0.5"
              min={0.1}
              max={64}
              value={cpuLimit}
              onChange={e => setCpuLimit(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">端口</label>
            <input
              type="number"
              value={service.port}
              disabled
              className="w-full px-3 py-2 bg-slate-800/60 border border-slate-700 rounded-lg text-slate-500 cursor-not-allowed"
            />
            <p className="mt-1 text-xs text-slate-500">重新部署时可修改</p>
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

        <fieldset className="space-y-4 border-t border-slate-800 pt-4">
          <legend className="px-1 text-sm font-medium text-slate-300">健康检查</legend>
          <div className="grid grid-cols-2 rounded-lg border border-slate-700 bg-slate-800 p-1">
            {(['tcp', 'http'] as const).map(type => (
              <button
                key={type}
                type="button"
                onClick={() => setHealthType(type)}
                className={`px-3 py-1.5 text-sm font-medium transition-colors ${
                  healthType === type ? 'rounded-md bg-blue-600 text-white' : 'text-slate-400 hover:text-white'
                }`}
              >
                {type.toUpperCase()}
              </button>
            ))}
          </div>

          {healthType === 'http' && (
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-[1fr_10rem]">
              <div>
                <label className="mb-1 block text-sm text-slate-400">请求路径</label>
                <input
                  type="text"
                  value={healthPath}
                  onChange={e => setHealthPath(e.target.value)}
                  placeholder="/health"
                  className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none"
                />
              </div>
              <div>
                <label className="mb-1 block text-sm text-slate-400">期望状态码</label>
                <input
                  type="number"
                  min={100}
                  max={599}
                  value={expectedStatus}
                  onChange={e => setExpectedStatus(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none"
                />
              </div>
            </div>
          )}

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
            <div>
              <label className="mb-1 block text-sm text-slate-400">超时（秒）</label>
              <input type="number" min={1} max={30} value={timeoutSeconds} onChange={e => setTimeoutSeconds(Number(e.target.value))} className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none" />
            </div>
            <div>
              <label className="mb-1 block text-sm text-slate-400">间隔（秒）</label>
              <input type="number" min={5} max={300} value={intervalSeconds} onChange={e => setIntervalSeconds(Number(e.target.value))} className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none" />
            </div>
            <div>
              <label className="mb-1 block text-sm text-slate-400">失败阈值</label>
              <input type="number" min={1} max={10} value={failureThreshold} onChange={e => setFailureThreshold(Number(e.target.value))} className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none" />
            </div>
          </div>
        </fieldset>

        <div className="bg-blue-500/10 border border-blue-500/30 rounded-lg p-2">
          <p className="text-xs text-blue-300">内存与 CPU 保存后立即应用到现有容器。</p>
        </div>

        <div className="flex gap-2 justify-end">
          <button onClick={onCancel} className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors">
            取消
          </button>
          <button
            onClick={() => onSave({
              name,
              memory_limit_mb: memoryMB,
              cpu_limit: cpuLimit,
              auto_restart: autoRestart,
              health_check_type: healthType,
              health_check_path: healthPath,
              health_check_expected_status: expectedStatus,
              health_check_timeout_seconds: timeoutSeconds,
              health_check_interval_seconds: intervalSeconds,
              health_check_failure_threshold: failureThreshold,
            })}
            className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
          >
            保存
          </button>
        </div>
      </div>
    </div>
  );
}
