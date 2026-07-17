import { useState } from 'react';
import useSWR from 'swr';
import { api, type EnvVar } from '../../api/client';
import { EnvVarEditor } from './EnvVarEditor';

export function EnvVarsPanel({ serviceId }: { serviceId: string }) {
  const { data: envVars, mutate: mutateEnv } = useSWR<EnvVar[]>(
    `/api/v1/services/${serviceId}/env`,
    () => api.services.env.list(serviceId)
  );
  const [editingEnv, setEditingEnv] = useState<EnvVar | null>(null);
  const [showEnvEditor, setShowEnvEditor] = useState(false);

  const handleSaveEnv = async (key: string, value: string, isSecret: boolean) => {
    try {
      let result: { needs_redeploy: boolean };
      if (editingEnv) {
        result = await api.services.env.update(serviceId, editingEnv.id, { key, value, is_secret: isSecret });
      } else {
        result = await api.services.env.create(serviceId, { key, value, is_secret: isSecret });
      }
      mutateEnv();
      setShowEnvEditor(false);
      setEditingEnv(null);
      if (result.needs_redeploy) {
        alert('环境变量已保存，重新部署服务后生效。');
      }
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleDeleteEnv = async (varId: string) => {
    if (!confirm('确定删除此环境变量？')) return;
    try {
      const result = await api.services.env.delete(serviceId, varId);
      mutateEnv();
      if (result.needs_redeploy) {
        alert('环境变量已删除，重新部署服务后生效。');
      }
    } catch (err: any) {
      alert(err.message);
    }
  };

  return (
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
            <div key={v.id} className="flex flex-col gap-2 rounded-lg bg-slate-800 p-2 sm:flex-row sm:items-center sm:justify-between">
              <div className="flex min-w-0 flex-1 items-center gap-2">
                <code className="max-w-[45%] truncate font-mono text-sm text-blue-400" title={v.key}>{v.key}</code>
                {v.is_secret && <span className="text-xs text-amber-400">🔒</span>}
                <span className="text-slate-600">=</span>
                <code className="text-sm text-slate-300 font-mono truncate">{v.value}</code>
              </div>
              <div className="ml-2 flex self-end gap-1 sm:self-auto">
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
  );
}
