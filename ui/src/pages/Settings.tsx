import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import useSWR from 'swr';
import { api, type RuntimeStatus, type NetworkStatus, type SystemInfo, type UpdateStatus } from '../api/client';

export function SettingsPage() {
  const navigate = useNavigate();
  const { data: runtime } = useSWR<RuntimeStatus>('/api/v1/system/runtime/status', () => api.system.runtimeStatus());
  const { data: network, mutate: mutateNetwork } = useSWR<NetworkStatus>('/api/v1/network/status', () => api.network.status());
  const { data: sysInfo } = useSWR<SystemInfo>('/api/v1/system/info', () => api.system.info(), { refreshInterval: 5000 });
  const { data: autostart, mutate: mutateAutostart } = useSWR<{ enabled: boolean }>('/api/v1/system/autostart', () => api.system.getAutostart());
  const { data: frpStatus } = useSWR<{ active: boolean; installed: boolean }>('/api/v1/network/frp/status', () => api.network.frpStatus());
  const { data: updateStatus, mutate: mutateUpdateStatus } = useSWR<UpdateStatus>(
    '/api/v1/system/update/status',
    () => api.system.updateStatus(),
    { refreshInterval: 1500 },
  );

  const [tunnelLoading, setTunnelLoading] = useState(false);
  const [firewallLoading, setFirewallLoading] = useState(false);
  const [updateLoading, setUpdateLoading] = useState(false);
  const [importLoading, setImportLoading] = useState(false);
  const [frpLoading, setFrpLoading] = useState(false);

  // FRP form
  const [frpServer, setFrpServer] = useState('');
  const [frpPort, setFrpPort] = useState(7000);
  const [frpToken, setFrpToken] = useState('');
  const [frpLocalPort, setFrpLocalPort] = useState(80);
  const [frpRemotePort, setFrpRemotePort] = useState(80);

  const handleInstall = () => {
    navigate('/environment');
  };

  const handleStartTunnel = async () => {
    setTunnelLoading(true);
    try {
      await api.network.startTunnel();
      setTimeout(() => mutateNetwork(), 2000);
    } catch (err: any) {
      alert(err.message);
    } finally {
      setTunnelLoading(false);
    }
  };

  const handleStopTunnel = async () => {
    setTunnelLoading(true);
    try {
      await api.network.stopTunnel();
      setTimeout(() => mutateNetwork(), 1000);
    } catch (err: any) {
      alert(err.message);
    } finally {
      setTunnelLoading(false);
    }
  };

  const handleOpenFirewall = async () => {
    setFirewallLoading(true);
    try {
      await api.network.openFirewall();
      setTimeout(() => mutateNetwork(), 1000);
    } catch (err: any) {
      alert(err.message);
    } finally {
      setFirewallLoading(false);
    }
  };

  const handleAutostart = async (enabled: boolean) => {
    try {
      await api.system.setAutostart(enabled);
      mutateAutostart();
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleCheckUpdate = async () => {
    setUpdateLoading(true);
    try {
      const info = await api.system.checkUpdate();
      if (info.has_update) {
        if (confirm(`发现新版本 ${info.latest_version}！\n\n${info.release_note?.substring(0, 200) || ''}\n\n是否立即更新？`)) {
          await api.system.applyUpdate();
          await mutateUpdateStatus();
        }
      } else {
        alert(`当前已是最新版本 (${info.current_version})`);
      }
    } catch (err: any) {
      alert('检查更新失败: ' + err.message);
    } finally {
      setUpdateLoading(false);
    }
  };

  const handleExport = async () => {
    try {
      const data = await api.system.exportData();
      const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `homeserv-export-${new Date().toISOString().split('T')[0]}.json`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err: any) {
      alert('导出失败: ' + err.message);
    }
  };

  const handleImport = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setImportLoading(true);
    try {
      const text = await file.text();
      const data = JSON.parse(text);
      const result = await api.system.importData(data);
      alert(`导入完成：服务 ${result.services}，数据库 ${result.databases}，环境变量 ${result.env_vars}，端点 ${result.endpoints}`);
    } catch (err: any) {
      alert('导入失败: ' + err.message);
    } finally {
      setImportLoading(false);
    }
  };

  const handleFrpStart = async () => {
    if (!frpServer) { alert('请输入 FRP 服务器地址'); return; }
    setFrpLoading(true);
    try {
      await api.network.frpStart({
        server_addr: frpServer,
        server_port: frpPort,
        token: frpToken,
        local_port: frpLocalPort,
        remote_port: frpRemotePort,
      });
      alert('FRP 隧道已启动');
    } catch (err: any) {
      alert(err.message);
    } finally {
      setFrpLoading(false);
    }
  };

  const handleFrpStop = async () => {
    setFrpLoading(true);
    try {
      await api.network.frpStop();
      alert('FRP 隧道已停止');
    } catch (err: any) {
      alert(err.message);
    } finally {
      setFrpLoading(false);
    }
  };

  const formatUptime = (seconds: number) => {
    const d = Math.floor(seconds / 86400);
    const h = Math.floor((seconds % 86400) / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    if (d > 0) return `${d}天 ${h}小时`;
    if (h > 0) return `${h}小时 ${m}分钟`;
    return `${m}分钟`;
  };

  const updateProgress = updateStatus?.total_bytes
    ? Math.min(100, Math.round(((updateStatus.downloaded_bytes || 0) / updateStatus.total_bytes) * 100))
    : null;

  return (
    <div className="p-6 max-w-2xl mx-auto space-y-6">
      <h2 className="text-2xl font-bold text-white">设置</h2>

      {/* System Info */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-3">
        <h3 className="text-lg font-medium text-white">系统信息</h3>
        <div className="space-y-2">
          <div className="flex justify-between">
            <span className="text-sm text-slate-400">版本</span>
            <span className="text-sm text-white">{sysInfo?.version || '0.3.0'}</span>
          </div>
          <div className="flex justify-between">
            <span className="text-sm text-slate-400">运行时长</span>
            <span className="text-sm text-white">{sysInfo ? formatUptime(sysInfo.uptime) : '--'}</span>
          </div>
          <div className="flex justify-between">
            <span className="text-sm text-slate-400">启动时间</span>
            <span className="text-sm text-white">{sysInfo?.start_time || '--'}</span>
          </div>
        </div>
        <div className="flex gap-2 pt-2">
          <button
            onClick={handleCheckUpdate}
            disabled={updateLoading || updateStatus?.in_progress}
            className="px-4 py-2 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white rounded-lg text-sm transition-colors"
          >
            {updateLoading ? '检查中...' : updateStatus?.in_progress ? '更新进行中' : '检查更新'}
          </button>
        </div>
        {updateStatus && updateStatus.state !== 'idle' && (
          <div className={`border rounded-lg p-3 ${
            updateStatus.state === 'failed'
              ? 'bg-red-500/10 border-red-500/30'
              : 'bg-blue-500/10 border-blue-500/30'
          }`}>
            <p className={`text-sm ${updateStatus.state === 'failed' ? 'text-red-300' : 'text-blue-300'}`}>
              {updateStatus.state === 'checking' && '正在检查发布版本'}
              {updateStatus.state === 'downloading' && `正在下载更新${updateProgress !== null ? ` (${updateProgress}%)` : ''}`}
              {updateStatus.state === 'verifying' && '正在校验更新包'}
              {updateStatus.state === 'restarting' && '校验完成，应用即将重启'}
              {updateStatus.state === 'failed' && '更新失败'}
            </p>
            {updateStatus.error && <p className="mt-1 text-xs text-red-400 break-all">{updateStatus.error}</p>}
          </div>
        )}
      </div>

      {/* Autostart */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-3">
        <h3 className="text-lg font-medium text-white">开机自启动</h3>
        <div className="flex items-center justify-between">
          <div>
            <p className="text-sm text-slate-300">开机时自动启动 HomeServ</p>
            <p className="text-xs text-slate-500 mt-0.5">启动后最小化到系统托盘</p>
          </div>
          <label className="relative inline-flex items-center cursor-pointer">
            <input
              type="checkbox"
              checked={autostart?.enabled ?? false}
              onChange={(e) => handleAutostart(e.target.checked)}
              className="sr-only peer"
            />
            <div className="w-11 h-6 bg-slate-700 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-0.5 after:left-[2px] after:bg-white after:rounded-full after:h-5 after:w-5 after:transition-all peer-checked:bg-blue-600"></div>
          </label>
        </div>
      </div>

      {/* Runtime */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-4">
        <h3 className="text-lg font-medium text-white">运行时环境</h3>
        <div className="space-y-3">
          <RuntimeRow label="WSL2 实例" installed={runtime?.wsl2_installed} />
          <RuntimeRow label="Containerd" installed={runtime?.containerd_ready} />
          <RuntimeRow label="Traefik" installed={runtime?.traefik_ready} />
        </div>
        {runtime && (!runtime.wsl2_installed || !runtime.containerd_ready || !runtime.traefik_ready) && (
          <button
            onClick={handleInstall}
            className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
          >
            🔍 检测并安装缺失组件
          </button>
        )}
      </div>

      {/* Network */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-4">
        <h3 className="text-lg font-medium text-white">公网访问</h3>
        <div className="space-y-3">
          <div className="flex items-center justify-between">
            <span className="text-sm text-slate-300">IPv6 公网</span>
            <span className={`text-sm ${network?.has_ipv6_public ? 'text-green-400' : 'text-slate-500'}`}>
              {network?.has_ipv6_public ? `✓ ${network?.ipv6_address}` : '✗ 不可用'}
            </span>
          </div>
          <div className="flex items-center justify-between">
            <span className="text-sm text-slate-300">Cloudflared</span>
            <span className={`text-sm ${network?.cloudflare_ready ? 'text-green-400' : 'text-slate-500'}`}>
              {network?.cloudflare_ready ? '✓ 已安装' : '✗ 未安装'}
            </span>
          </div>
          <div className="flex items-center justify-between">
            <span className="text-sm text-slate-300">穿透隧道</span>
            <span className={`text-sm ${network?.tunnel_active ? 'text-green-400' : 'text-slate-500'}`}>
              {network?.tunnel_active ? `✓ ${network?.tunnel_type}` : '✗ 未启动'}
            </span>
          </div>
          {network?.tunnel_domain && (
            <div className="flex items-center justify-between">
              <span className="text-sm text-slate-300">公网域名</span>
              <span className="text-sm text-blue-400">{network.tunnel_domain}</span>
            </div>
          )}
          <div className="flex items-center justify-between">
            <span className="text-sm text-slate-300">防火墙 (80/443)</span>
            <span className={`text-sm ${network?.firewall_open ? 'text-green-400' : 'text-amber-400'}`}>
              {network?.firewall_open ? '✓ 已放行' : '✗ 未放行'}
            </span>
          </div>
        </div>
        <div className="flex gap-2 pt-2 flex-wrap">
          {!network?.tunnel_active ? (
            <button
              onClick={handleStartTunnel}
              disabled={tunnelLoading || !network?.cloudflare_ready}
              className="px-4 py-2 bg-green-600 hover:bg-green-700 disabled:opacity-50 text-white rounded-lg text-sm transition-colors"
            >
              {tunnelLoading ? '启动中...' : '启动 Cloudflare Tunnel'}
            </button>
          ) : (
            <button
              onClick={handleStopTunnel}
              disabled={tunnelLoading}
              className="px-4 py-2 bg-red-600 hover:bg-red-700 disabled:opacity-50 text-white rounded-lg text-sm transition-colors"
            >
              {tunnelLoading ? '停止中...' : '停止隧道'}
            </button>
          )}
          {!network?.firewall_open && (
            <button
              onClick={handleOpenFirewall}
              disabled={firewallLoading}
              className="px-4 py-2 bg-amber-600 hover:bg-amber-700 disabled:opacity-50 text-white rounded-lg text-sm transition-colors"
            >
              {firewallLoading ? '放行中...' : '放行防火墙 (需管理员)'}
            </button>
          )}
        </div>
      </div>

      {/* FRP Tunnel */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-4">
        <h3 className="text-lg font-medium text-white">FRP 高级穿透</h3>
        <p className="text-xs text-slate-500">使用自建 FRP 服务器进行内网穿透</p>
        {frpStatus?.active && (
          <div className="bg-green-500/10 border border-green-500/30 rounded-lg p-2">
            <p className="text-xs text-green-400">✓ FRP 隧道已运行</p>
          </div>
        )}
        {frpStatus && !frpStatus.installed && (
          <div className="bg-amber-500/10 border border-amber-500/30 rounded-lg p-2 flex items-center justify-between">
            <p className="text-xs text-amber-400">⚠ frpc 未安装，需要在 WSL2 中安装 FRP 客户端</p>
            <button
              onClick={() => navigate('/environment')}
              className="px-3 py-1 bg-amber-600 hover:bg-amber-700 text-white rounded text-xs transition-colors"
            >
              前往安装
            </button>
          </div>
        )}
        <div className="grid grid-cols-2 gap-3">
          <div className="col-span-2">
            <label className="block text-xs text-slate-400 mb-1">FRP 服务器地址</label>
            <input
              type="text"
              value={frpServer}
              onChange={(e) => setFrpServer(e.target.value)}
              placeholder="your-server.com"
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white text-sm focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-xs text-slate-400 mb-1">服务器端口</label>
            <input
              type="number"
              value={frpPort}
              onChange={(e) => setFrpPort(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white text-sm focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-xs text-slate-400 mb-1">Token (可选)</label>
            <input
              type="text"
              value={frpToken}
              onChange={(e) => setFrpToken(e.target.value)}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white text-sm focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-xs text-slate-400 mb-1">本地端口</label>
            <input
              type="number"
              value={frpLocalPort}
              onChange={(e) => setFrpLocalPort(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white text-sm focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-xs text-slate-400 mb-1">远程端口</label>
            <input
              type="number"
              value={frpRemotePort}
              onChange={(e) => setFrpRemotePort(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white text-sm focus:outline-none focus:border-blue-500"
            />
          </div>
        </div>
        <div className="flex gap-2">
          <button
            onClick={handleFrpStart}
            disabled={frpLoading}
            className="px-4 py-2 bg-green-600 hover:bg-green-700 disabled:opacity-50 text-white rounded-lg text-sm transition-colors"
          >
            {frpLoading ? '处理中...' : '启动 FRP'}
          </button>
          {frpStatus?.active && (
            <button
              onClick={handleFrpStop}
              disabled={frpLoading}
              className="px-4 py-2 bg-red-600 hover:bg-red-700 disabled:opacity-50 text-white rounded-lg text-sm transition-colors"
            >
              停止 FRP
            </button>
          )}
        </div>
      </div>

      {/* Data Import/Export */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-3">
        <h3 className="text-lg font-medium text-white">数据管理</h3>
        <p className="text-xs text-slate-500">导出或导入服务配置（不含容器数据）</p>
        <div className="flex gap-2">
          <button
            onClick={handleExport}
            className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors"
          >
            📥 导出配置
          </button>
          <label className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors cursor-pointer">
            📤 导入配置
            <input
              type="file"
              accept=".json"
              className="hidden"
              onChange={handleImport}
              disabled={importLoading}
            />
          </label>
          {importLoading && <span className="text-sm text-slate-400 self-center">导入中...</span>}
        </div>
      </div>
    </div>
  );
}

function RuntimeRow({ label, installed }: { label: string; installed?: boolean }) {
  return (
    <div className="flex items-center justify-between">
      <span className="text-sm text-slate-300">{label}</span>
      <span className={`text-sm ${installed ? 'text-green-400' : 'text-slate-500'}`}>
        {installed ? '✓ 已安装' : '✗ 未安装'}
      </span>
    </div>
  );
}
