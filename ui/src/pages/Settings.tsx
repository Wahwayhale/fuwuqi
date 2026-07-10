import { useState } from 'react';
import useSWR from 'swr';
import { api, type RuntimeStatus, type NetworkStatus } from '../api/client';

export function SettingsPage() {
  const { data: runtime, mutate: mutateRuntime } = useSWR<RuntimeStatus>('/api/v1/system/runtime/status', () => api.system.runtimeStatus());
  const { data: network, mutate: mutateNetwork } = useSWR<NetworkStatus>('/api/v1/network/status', () => api.network.status());
  const [tunnelLoading, setTunnelLoading] = useState(false);
  const [firewallLoading, setFirewallLoading] = useState(false);

  const handleInstall = async () => {
    await api.system.runtimeInstall();
    setTimeout(() => mutateRuntime(), 3000);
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

  return (
    <div className="p-6 max-w-2xl mx-auto space-y-6">
      <h2 className="text-2xl font-bold text-white">设置</h2>

      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-4">
        <h3 className="text-lg font-medium text-white">运行时环境</h3>
        <div className="space-y-3">
          <RuntimeRow label="WSL2 实例" installed={runtime?.wsl2_installed} />
          <RuntimeRow label="Containerd" installed={runtime?.containerd_ready} />
          <RuntimeRow label="Traefik" installed={runtime?.traefik_ready} />
        </div>
        {runtime && !runtime.containerd_ready && (
          <button
            onClick={handleInstall}
            className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
          >
            安装/修复运行时
          </button>
        )}
      </div>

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

        <div className="flex gap-2 pt-2">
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

      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4 space-y-3">
        <h3 className="text-lg font-medium text-white">系统信息</h3>
        <p className="text-sm text-slate-400">版本: 0.1.0</p>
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
