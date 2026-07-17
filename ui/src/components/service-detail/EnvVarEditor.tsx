import { useState } from 'react';
import { type EnvVar } from '../../api/client';

export function EnvVarEditor({ envVar, onSave, onCancel }: {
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
