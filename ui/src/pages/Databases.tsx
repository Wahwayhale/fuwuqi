import { useState } from 'react';
import { api } from '../api/client';

const DB_TYPES = [
  { type: 'mysql', label: 'MySQL', version: '8.0', icon: '🐬', desc: '最流行的关系型数据库' },
  { type: 'postgresql', label: 'PostgreSQL', version: '16', icon: '🐘', desc: '功能最强大的开源数据库' },
  { type: 'redis', label: 'Redis', version: '7', icon: '🔴', desc: '高性能键值缓存数据库' },
  { type: 'mongodb', label: 'MongoDB', version: '7', icon: '🍃', desc: '灵活的文档型数据库' },
];

export function DatabasesPage() {
  const [selected, setSelected] = useState<string | null>(null);
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<any>(null);
  const [error, setError] = useState('');

  const handleCreate = async () => {
    if (!selected) return;
    setError('');
    setLoading(true);
    try {
      const dbType = DB_TYPES.find(d => d.type === selected)!;
      const res = await api.databases.create({
        name: name || `${selected}-db`,
        db_type: selected,
        db_version: dbType.version,
        password,
        disk_limit_gb: 5,
      });
      setResult(res);
    } catch (err: any) {
      setError(err.message);
    } finally {
      setLoading(false);
    }
  };

  if (result) {
    return (
      <div className="p-6 max-w-2xl mx-auto">
        <div className="text-center py-12">
          <div className="text-5xl mb-4">✅</div>
          <p className="text-lg text-white mb-2">数据库创建成功！</p>
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 mt-4 text-left">
            <p className="text-sm text-slate-400 mb-1">连接地址</p>
            <code className="text-sm text-green-400 break-all">{result.connection_url}</code>
          </div>
          <button
            onClick={() => { setResult(null); setSelected(null); setName(''); setPassword(''); }}
            className="mt-6 px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
          >
            创建更多
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="p-6 max-w-2xl mx-auto">
      <h2 className="text-2xl font-bold text-white mb-6">数据库市场</h2>

      <div className="grid grid-cols-2 gap-4 mb-6">
        {DB_TYPES.map((db) => (
          <button
            key={db.type}
            onClick={() => setSelected(db.type)}
            className={`p-4 rounded-xl border text-left transition-colors ${
              selected === db.type
                ? 'bg-blue-600/20 border-blue-500'
                : 'bg-slate-900 border-slate-800 hover:border-slate-700'
            }`}
          >
            <div className="text-2xl mb-2">{db.icon}</div>
            <p className="text-sm font-medium text-white">{db.label}</p>
            <p className="text-xs text-slate-500 mt-1">{db.desc}</p>
          </button>
        ))}
      </div>

      {selected && (
        <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-4">
          <h3 className="text-lg font-medium text-white">配置 {DB_TYPES.find(d => d.type === selected)?.label}</h3>
          <div>
            <label className="block text-sm text-slate-400 mb-1">实例名称</label>
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={`${selected}-db`}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">管理员密码</label>
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
              required
              minLength={6}
            />
          </div>
          {error && <p className="text-red-400 text-sm">{error}</p>}
          <button
            onClick={handleCreate}
            disabled={loading || !password}
            className="w-full py-2 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white rounded-lg text-sm font-medium transition-colors"
          >
            {loading ? '创建中...' : '创建数据库'}
          </button>
        </div>
      )}
    </div>
  );
}