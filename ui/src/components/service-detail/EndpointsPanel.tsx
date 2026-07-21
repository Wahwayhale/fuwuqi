import { useState } from 'react';
import useSWR from 'swr';
import { api, type EndpointInfo } from '../../api/client';

export function EndpointsPanel({ serviceId }: { serviceId: string }) {
  const { data: endpoints, mutate: mutateEndpoints } = useSWR<EndpointInfo[]>(
    '/api/v1/endpoints',
    () => api.endpoints.list()
  );
  const [newDomain, setNewDomain] = useState('');
  const [showEndpointForm, setShowEndpointForm] = useState(false);
  const [creatingEndpoint, setCreatingEndpoint] = useState(false);
  const [syncingCertificates, setSyncingCertificates] = useState(false);

  const handleCreateEndpoint = async () => {
    if (!newDomain) return;
    setCreatingEndpoint(true);
    try {
      await api.endpoints.create(serviceId, newDomain);
      mutateEndpoints();
      setNewDomain('');
      setShowEndpointForm(false);
    } catch (err: any) {
      alert(err.message);
    } finally {
      setCreatingEndpoint(false);
    }
  };

  const handleDeleteEndpoint = async (endpointId: string) => {
    try {
      await api.endpoints.delete(endpointId);
      mutateEndpoints();
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleCertificateSync = async () => {
    setSyncingCertificates(true);
    try {
      await api.endpoints.sync();
      await mutateEndpoints();
    } catch (err: any) {
      alert(err.message);
    } finally {
      setSyncingCertificates(false);
    }
  };

  const sslPresentation: Record<string, { label: string; color: string }> = {
    active: { label: '有效', color: 'text-green-400' },
    expiring: { label: '即将到期', color: 'text-amber-400' },
    expired: { label: '已过期', color: 'text-red-400' },
    failed: { label: '签发失败', color: 'text-red-400' },
    pending: { label: '签发中', color: 'text-yellow-400' },
  };

  return (
    <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
      <div className="flex items-center justify-between mb-3">
        <h3 className="text-sm font-medium text-slate-400">公网访问 / 自定义域名</h3>
        <div className="flex items-center gap-2">
          <button
            type="button"
            title="同步 SSL 证书状态"
            onClick={handleCertificateSync}
            disabled={syncingCertificates}
            className="h-8 w-8 rounded-lg border border-slate-700 bg-slate-800 text-base text-slate-300 transition-colors hover:bg-slate-700 disabled:opacity-50"
          >
            ↻
          </button>
          <button
            onClick={() => setShowEndpointForm(!showEndpointForm)}
            className="px-3 py-1 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-xs transition-colors"
          >
            + 绑定域名
          </button>
        </div>
      </div>
      {showEndpointForm && (
        <div className="mb-3 p-3 bg-slate-800 rounded-lg space-y-2">
          <input
            type="text"
            value={newDomain}
            onChange={e => setNewDomain(e.target.value)}
            placeholder="例如: myapp.example.com"
            className="w-full px-3 py-2 bg-slate-900 border border-slate-700 rounded-lg text-white text-sm focus:outline-none focus:border-blue-500"
          />
          <p className="text-xs text-slate-500">绑定后将通过 Cloudflare Tunnel 或反向代理提供 HTTPS 访问</p>
          <div className="flex gap-2 justify-end">
            <button onClick={() => setShowEndpointForm(false)} className="px-3 py-1 text-xs text-slate-400 hover:text-white">取消</button>
            <button
              onClick={handleCreateEndpoint}
              disabled={creatingEndpoint || !newDomain}
              className="px-3 py-1 text-xs bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white rounded transition-colors"
            >
              {creatingEndpoint ? '创建中...' : '确认绑定'}
            </button>
          </div>
        </div>
      )}
      {endpoints && endpoints.filter(e => e.service_id === serviceId).length > 0 ? (
        <div className="space-y-2">
          {endpoints.filter(e => e.service_id === serviceId).map((ep) => {
            const ssl = sslPresentation[ep.ssl_status] || sslPresentation.pending;
            return (
            <div key={ep.id} className="flex flex-col gap-2 rounded-lg bg-slate-800 p-2 sm:flex-row sm:items-center sm:justify-between">
              <div className="min-w-0 space-y-1">
                <a
                  href={`https://${ep.domain}`}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="break-all text-sm text-blue-400 hover:underline"
                >
                  {ep.domain} ↗
                </a>
                <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-slate-500">
                  <span>类型: {ep.domain_type}</span>
                  <span>穿透: {ep.tunnel_type}</span>
                  <span className={ssl.color}>
                    SSL: {ssl.label}
                  </span>
                  {ep.ssl_expires_at && <span>到期: {new Date(ep.ssl_expires_at).toLocaleDateString()}</span>}
                </div>
              </div>
              <button
                onClick={() => handleDeleteEndpoint(ep.id)}
                className="self-end px-2 py-0.5 text-xs text-red-400 hover:text-red-300 sm:self-auto"
              >
                删除
              </button>
            </div>
          )})}
        </div>
      ) : (
        <p className="text-sm text-slate-500 text-center py-2">暂无绑定域名</p>
      )}
    </div>
  );
}
