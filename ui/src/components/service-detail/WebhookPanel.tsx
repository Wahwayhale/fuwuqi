import { useState } from 'react';
import { api, type Service } from '../../api/client';

export function WebhookPanel({ service, onSaved }: {
  service: Service;
  onSaved: () => void;
}) {
  const [webhookSecret, setWebhookSecret] = useState('');
  const [showWebhookEditor, setShowWebhookEditor] = useState(false);
  const [copied, setCopied] = useState(false);

  const handleSaveWebhook = async () => {
    try {
      await api.webhook.update(service.id, webhookSecret);
      onSaved();
      setShowWebhookEditor(false);
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleCopyWebhookURL = () => {
    if (!service.webhook_url) return;
    const fullURL = window.location.origin + service.webhook_url;
    navigator.clipboard.writeText(fullURL);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  return (
    <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
      <div className="flex items-center justify-between mb-3">
        <h3 className="text-sm font-medium text-slate-400">Webhook 自动部署</h3>
        <button
          onClick={() => setShowWebhookEditor(!showWebhookEditor)}
          className="px-3 py-1 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-xs transition-colors"
        >
          {service.webhook_secret_set ? '修改密钥' : '设置密钥'}
        </button>
      </div>
      {service.webhook_secret_set ? (
        <div className="space-y-2">
          <div className="flex items-center justify-between p-2 bg-slate-800 rounded-lg">
            <div className="flex-1 min-w-0">
              <span className="text-xs text-slate-400 block mb-1">Webhook URL</span>
              <code className="text-sm text-blue-400 font-mono break-all">
                {window.location.origin}{service.webhook_url}
              </code>
            </div>
            <button
              onClick={handleCopyWebhookURL}
              className="ml-2 px-2 py-1 text-xs bg-slate-700 hover:bg-slate-600 text-white rounded transition-colors whitespace-nowrap"
            >
              {copied ? '✓ 已复制' : '复制'}
            </button>
          </div>
          <div className="flex items-center justify-between p-2 bg-slate-800 rounded-lg">
            <div className="flex-1 min-w-0">
              <span className="text-xs text-slate-400 block mb-1">密钥</span>
              <code className="text-sm text-amber-400 font-mono">••••••••（已设置）</code>
            </div>
          </div>
          <p className="text-xs text-slate-500">
            在 GitHub/GitLab 的 Webhook 设置中填入上述 URL，Content-Type 选 application/json，
            Secret 填入你设置的密钥。推送代码后将自动触发重新部署。
          </p>
        </div>
      ) : (
        <p className="text-sm text-slate-500 text-center py-2">
          未设置 Webhook 密钥。设置后可支持 Git 推送自动部署。
        </p>
      )}
      {showWebhookEditor && (
        <div className="mt-3 p-3 bg-slate-800 rounded-lg space-y-3">
          <h4 className="text-sm font-medium text-white">设置 Webhook 密钥</h4>
          <div>
            <label className="block text-xs text-slate-400 mb-1">密钥（留空则清除）</label>
            <input
              type="text"
              value={webhookSecret}
              onChange={e => setWebhookSecret(e.target.value)}
              placeholder="输入用于验签的密钥"
              className="w-full px-3 py-2 bg-slate-900 border border-slate-700 rounded text-white text-sm font-mono focus:outline-none focus:border-blue-500"
            />
          </div>
          <div className="flex gap-2 justify-end">
            <button onClick={() => { setShowWebhookEditor(false); setWebhookSecret(''); }} className="px-3 py-1 text-xs text-slate-400 hover:text-white">取消</button>
            <button onClick={handleSaveWebhook} className="px-3 py-1 text-xs bg-blue-600 hover:bg-blue-700 text-white rounded transition-colors">保存</button>
          </div>
        </div>
      )}
    </div>
  );
}
