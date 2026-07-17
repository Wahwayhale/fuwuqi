import { useState } from 'react';
import useSWR from 'swr';
import { api, type DatabaseInfo, type BackupInfo } from '../api/client';

const DB_TYPES = [
  { type: 'mysql', label: 'MySQL', version: '8.0', icon: '🐬', desc: '最流行的关系型数据库' },
  { type: 'postgresql', label: 'PostgreSQL', version: '16', icon: '🐘', desc: '功能最强大的开源数据库' },
  { type: 'redis', label: 'Redis', version: '7', icon: '🔴', desc: '高性能键值缓存数据库' },
  { type: 'mongodb', label: 'MongoDB', version: '7', icon: '🍃', desc: '灵活的文档型数据库' },
];

export function DatabasesPage() {
  const [tab, setTab] = useState<'list' | 'create'>('list');
  const [selectedDb, setSelectedDb] = useState<DatabaseInfo | null>(null);

  if (selectedDb) {
    return <DatabaseDetail db={selectedDb} onBack={() => setSelectedDb(null)} />;
  }

  return (
    <div className="p-6 max-w-3xl mx-auto">
      <div className="flex items-center justify-between mb-6">
        <h2 className="text-2xl font-bold text-white">数据库</h2>
        <div className="flex gap-2">
          <button
            onClick={() => setTab('list')}
            className={`px-4 py-2 rounded-lg text-sm font-medium transition-colors ${
              tab === 'list' ? 'bg-blue-600 text-white' : 'bg-slate-800 text-slate-400 hover:bg-slate-700'
            }`}
          >
            我的数据库
          </button>
          <button
            onClick={() => setTab('create')}
            className={`px-4 py-2 rounded-lg text-sm font-medium transition-colors ${
              tab === 'create' ? 'bg-blue-600 text-white' : 'bg-slate-800 text-slate-400 hover:bg-slate-700'
            }`}
          >
            + 创建数据库
          </button>
        </div>
      </div>

      {tab === 'list' && <DatabaseList onSelect={setSelectedDb} />}
      {tab === 'create' && <CreateDatabase onCreated={() => setTab('list')} />}
    </div>
  );
}

function DatabaseList({ onSelect }: { onSelect: (db: DatabaseInfo) => void }) {
  const { data: databases, mutate } = useSWR<DatabaseInfo[]>('/api/v1/databases', () => api.databases.list());

  const handleDelete = async (id: string, name: string) => {
    if (!confirm(`确定删除数据库 ${name}？此操作不可恢复。`)) return;
    try {
      await api.databases.delete(id);
      mutate();
    } catch (err: any) {
      alert(err.message);
    }
  };

  if (!databases) {
    return <p className="text-slate-500 text-center py-8">加载中...</p>;
  }

  if (databases.length === 0) {
    return (
      <div className="text-center py-12 bg-slate-900 rounded-xl border border-slate-800">
        <p className="text-slate-500">还没有创建任何数据库</p>
      </div>
    );
  }

  const statusColors: Record<string, string> = {
    running: 'bg-green-500',
    stopped: 'bg-slate-500',
    error: 'bg-red-500',
    creating: 'bg-yellow-500 animate-pulse',
  };

  return (
    <div className="space-y-3">
      {databases.map((db) => (
        <div
          key={db.id}
          className="bg-slate-900 rounded-xl border border-slate-800 p-4 flex items-center justify-between hover:border-slate-700 transition-colors cursor-pointer"
          onClick={() => onSelect(db)}
        >
          <div className="flex items-center gap-3">
            <div className="text-2xl">{DB_TYPES.find(d => d.type === db.db_type)?.icon || '🗄️'}</div>
            <div>
              <p className="text-sm font-medium text-white">{db.name}</p>
              <p className="text-xs text-slate-500">
                {db.db_type} {db.db_version} · 端口 {db.internal_port} · {db.disk_limit_gb}GB
              </p>
            </div>
          </div>
          <div className="flex items-center gap-3">
            <div className="flex items-center gap-1.5">
              <div className={`w-2 h-2 rounded-full ${statusColors[db.status] || 'bg-slate-500'}`} />
              <span className="text-xs text-slate-400">{db.status}</span>
            </div>
            <button
              onClick={(e) => { e.stopPropagation(); handleDelete(db.id, db.name); }}
              className="text-xs text-red-400 hover:text-red-300"
            >
              删除
            </button>
          </div>
        </div>
      ))}
    </div>
  );
}

function CreateDatabase({ onCreated }: { onCreated: () => void }) {
  const [selected, setSelected] = useState<string | null>(null);
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [diskGB, setDiskGB] = useState(5);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [result, setResult] = useState<any>(null);

  const handleCreate = async () => {
    if (!selected) return;
    setError('');
    if (password.length < 10) {
      setError('管理员密码至少10位');
      return;
    }
    setLoading(true);
    try {
      const dbType = DB_TYPES.find(d => d.type === selected)!;
      const res = await api.databases.create({
        name: name || `${selected}-db`,
        db_type: selected,
        db_version: dbType.version,
        password,
        disk_limit_gb: diskGB,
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
      <div className="text-center py-12 bg-slate-900 rounded-xl border border-slate-800">
        <div className="text-5xl mb-4">✅</div>
        <p className="text-lg text-white mb-2">数据库创建成功！</p>
        <div className="bg-slate-800 rounded-lg p-3 mt-4 mx-4 text-left">
          <p className="text-sm text-slate-400 mb-1">连接地址</p>
          <code className="text-sm text-green-400 break-all">{result.connection_url}</code>
        </div>
        <button
          onClick={onCreated}
          className="mt-6 px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
        >
          返回列表
        </button>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-2 gap-4">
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
              minLength={10}
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">磁盘限制 (GB)</label>
            <input
              type="number"
              value={diskGB}
              onChange={(e) => setDiskGB(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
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

function DatabaseDetail({ db, onBack }: { db: DatabaseInfo; onBack: () => void }) {
  const [backupLoading, setBackupLoading] = useState(false);
  const [restoreLoading, setRestoreLoading] = useState<string | null>(null);
  const [backupEnabled, setBackupEnabled] = useState(db.backup_enabled ?? false);
  const [retention, setRetention] = useState(db.backup_retention ?? 7);

  const { data: backups, mutate } = useSWR<BackupInfo[]>(
    `/api/v1/databases/${db.id}/backups`,
    () => api.databases.backups(db.id),
    { refreshInterval: 10000 }
  );

  const handleBackup = async () => {
    setBackupLoading(true);
    try {
      await api.databases.backup(db.id);
      mutate();
    } catch (err: any) {
      alert(err.message);
    } finally {
      setBackupLoading(false);
    }
  };

  const handleRestore = async (backupId: string) => {
    if (!confirm('确定恢复此备份？当前数据将被覆盖。')) return;
    setRestoreLoading(backupId);
    try {
      await api.databases.restore(db.id, backupId);
      alert('恢复成功');
    } catch (err: any) {
      alert(err.message);
    } finally {
      setRestoreLoading(null);
    }
  };

  const handleDeleteBackup = async (backupId: string) => {
    if (!confirm('确定删除此备份？')) return;
    try {
      await api.databases.deleteBackup(db.id, backupId);
      mutate();
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleBackupConfig = async (enabled: boolean, ret?: number) => {
    try {
      await api.databases.updateBackupConfig(db.id, {
        backup_enabled: enabled,
        backup_retention: ret,
      });
      setBackupEnabled(enabled);
      if (ret) setRetention(ret);
    } catch (err: any) {
      alert(err.message);
    }
  };

  return (
    <div className="p-6 max-w-3xl mx-auto space-y-6">
      <div className="flex items-center gap-3">
        <button onClick={onBack} className="text-slate-400 hover:text-white">← 返回</button>
        <h2 className="text-2xl font-bold text-white">{db.name}</h2>
        <span className="px-2 py-0.5 bg-slate-700 text-slate-300 rounded-full text-xs">
          {db.db_type} {db.db_version}
        </span>
      </div>

      {/* Connection info */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <h3 className="text-sm font-medium text-slate-400 mb-3">连接信息</h3>
        <div className="space-y-2">
          <div className="flex justify-between">
            <span className="text-sm text-slate-500">内部地址</span>
            <code className="text-sm text-green-400">{db.internal_host}:{db.internal_port}</code>
          </div>
          <div className="flex justify-between">
            <span className="text-sm text-slate-500">磁盘限制</span>
            <span className="text-sm text-white">{db.disk_limit_gb} GB</span>
          </div>
          <div className="flex justify-between">
            <span className="text-sm text-slate-500">状态</span>
            <span className="text-sm text-white">{db.status}</span>
          </div>
        </div>
      </div>

      {/* Backup config */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <h3 className="text-sm font-medium text-slate-400 mb-3">备份配置</h3>
        <div className="space-y-3">
          <div className="flex items-center justify-between">
            <span className="text-sm text-slate-300">自动备份</span>
            <label className="relative inline-flex items-center cursor-pointer">
              <input
                type="checkbox"
                checked={backupEnabled}
                onChange={(e) => handleBackupConfig(e.target.checked)}
                className="sr-only peer"
              />
              <div className="w-10 h-5 bg-slate-700 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-0.5 after:left-[2px] after:bg-white after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-blue-600"></div>
            </label>
          </div>
          <div className="flex items-center justify-between">
            <span className="text-sm text-slate-300">保留天数</span>
            <div className="flex items-center gap-2">
              <input
                type="number"
                value={retention}
                onChange={(e) => setRetention(Number(e.target.value))}
                className="w-16 px-2 py-1 bg-slate-800 border border-slate-700 rounded text-white text-sm text-center"
              />
              <button
                onClick={() => handleBackupConfig(backupEnabled, retention)}
                className="text-xs text-blue-400 hover:text-blue-300"
              >
                保存
              </button>
            </div>
          </div>
          <button
            onClick={handleBackup}
            disabled={backupLoading}
            className="px-4 py-2 bg-green-600 hover:bg-green-700 disabled:opacity-50 text-white rounded-lg text-sm transition-colors"
          >
            {backupLoading ? '备份中...' : '立即备份'}
          </button>
        </div>
      </div>

      {/* Backups list */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <h3 className="text-sm font-medium text-slate-400 mb-3">备份记录</h3>
        {backups && backups.length > 0 ? (
          <div className="space-y-2">
            {backups.map((b) => (
              <div key={b.id} className="flex items-center justify-between p-2 bg-slate-800 rounded-lg">
                <div className="flex items-center gap-3">
                  <span className={`text-xs px-2 py-0.5 rounded-full ${
                    b.status === 'success' ? 'bg-green-500/20 text-green-400' : 'bg-red-500/20 text-red-400'
                  }`}>
                    {b.status === 'success' ? '✓' : '✗'}
                  </span>
                  <div>
                    <p className="text-sm text-white">{new Date(b.created_at).toLocaleString()}</p>
                    <p className="text-xs text-slate-500">{b.file_size_mb.toFixed(1)} MB</p>
                  </div>
                </div>
                <div className="flex gap-2">
                  {b.status === 'success' && (
                    <button
                      onClick={() => handleRestore(b.id)}
                      disabled={restoreLoading === b.id}
                      className="text-xs text-blue-400 hover:text-blue-300 disabled:opacity-50"
                    >
                      {restoreLoading === b.id ? '恢复中...' : '恢复'}
                    </button>
                  )}
                  <button
                    onClick={() => handleDeleteBackup(b.id)}
                    className="text-xs text-red-400 hover:text-red-300"
                  >
                    删除
                  </button>
                </div>
              </div>
            ))}
          </div>
        ) : (
          <p className="text-sm text-slate-500 text-center py-4">暂无备份记录</p>
        )}
      </div>
    </div>
  );
}
