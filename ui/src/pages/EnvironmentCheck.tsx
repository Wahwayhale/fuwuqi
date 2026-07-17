import { useState, useEffect, useRef, useCallback } from 'react';
import { useNavigate } from 'react-router-dom';
import { api, type ComponentStatus, type InstallProgressEntry } from '../api/client';

type Phase = 'checking' | 'ready' | 'installing' | 'done' | 'error';

export function EnvironmentCheckPage() {
  const navigate = useNavigate();
  const [phase, setPhase] = useState<Phase>('checking');
  const [components, setComponents] = useState<ComponentStatus[]>([]);
  const [progress, setProgress] = useState<InstallProgressEntry[]>([]);
  const [errorMsg, setErrorMsg] = useState('');
  const eventSourceRef = useRef<EventSource | null>(null);
  const logEndRef = useRef<HTMLDivElement | null>(null);

  const checkComponents = useCallback(async () => {
    setPhase('checking');
    setErrorMsg('');
    try {
      const result = await api.system.checkComponents();
      setComponents(result.components);
      if (result.all_ready) {
        setPhase('ready');
      } else {
        setPhase('error');
      }
    } catch (err: any) {
      setErrorMsg(err.message);
      setPhase('error');
    }
  }, []);

  useEffect(() => {
    checkComponents();
  }, [checkComponents]);

  useEffect(() => {
    logEndRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [progress]);

  const handleInstall = async () => {
    setPhase('installing');
    setProgress([]);
    setErrorMsg('');

    try {
      await api.system.installComponents();
    } catch (err: any) {
      setErrorMsg(err.message);
      setPhase('error');
      return;
    }

    // Connect SSE for progress
    const token = localStorage.getItem('homeserv_token');
    const es = new EventSource(
      `/api/v1/system/components/install/stream?token=${encodeURIComponent(token || '')}`,
    );
    eventSourceRef.current = es;

    es.addEventListener('progress', (e: MessageEvent) => {
      try {
        const entry: InstallProgressEntry = JSON.parse(e.data);
        setProgress((prev) => [...prev, entry]);
      } catch {
        // ignore
      }
    });

    es.addEventListener('done', (e: MessageEvent) => {
      try {
        const data = JSON.parse(e.data);
        if (data.status === 'error') {
          setPhase('error');
        } else {
          setPhase('done');
        }
      } catch {
        setPhase('done');
      }
      es.close();
      eventSourceRef.current = null;
    });

    es.onerror = () => {
      es.close();
      eventSourceRef.current = null;
    };
  };

  useEffect(() => {
    return () => {
      eventSourceRef.current?.close();
    };
  }, []);

  const handleRecheck = () => {
    checkComponents();
  };

  const levelColors: Record<string, string> = {
    info: 'text-blue-400',
    success: 'text-green-400',
    warn: 'text-yellow-400',
    error: 'text-red-400',
  };

  const levelIcons: Record<string, string> = {
    info: 'ℹ️',
    success: '✅',
    warn: '⚠️',
    error: '❌',
  };

  return (
    <div className="p-6 max-w-4xl mx-auto">
      <div className="flex items-center justify-between mb-6">
        <div>
          <h2 className="text-2xl font-bold text-white">环境检测</h2>
          <p className="text-sm text-slate-400 mt-1">自动检测并安装运行所需的所有组件</p>
        </div>
        {phase !== 'installing' && (
          <button
            onClick={handleRecheck}
            className="px-4 py-2 bg-slate-800 hover:bg-slate-700 text-white rounded-lg text-sm transition-colors"
          >
            重新检测
          </button>
        )}
      </div>

      {/* Phase: Checking */}
      {phase === 'checking' && (
        <div className="flex flex-col items-center justify-center py-16">
          <div className="w-12 h-12 border-4 border-slate-700 border-t-blue-500 rounded-full animate-spin mb-4" />
          <p className="text-slate-400">正在检测系统组件...</p>
        </div>
      )}

      {/* Component List */}
      {(phase === 'error' || phase === 'ready' || phase === 'done') && components.length > 0 && (
        <>
          <div className="bg-slate-900 rounded-xl border border-slate-800 overflow-hidden mb-6">
            <div className="px-4 py-3 border-b border-slate-800 bg-slate-900/50">
              <h3 className="text-sm font-semibold text-slate-300">组件状态</h3>
            </div>
            <div className="divide-y divide-slate-800">
              {components.map((comp) => (
                <div key={comp.name} className="flex items-center gap-4 px-4 py-3">
                  <div className="text-2xl">
                    {comp.installed ? '✅' : comp.can_auto_install ? '📦' : '⚠️'}
                  </div>
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="text-sm font-medium text-white">{comp.label}</span>
                      {!comp.required && (
                        <span className="text-xs px-1.5 py-0.5 rounded bg-slate-800 text-slate-400">
                          可选
                        </span>
                      )}
                      {comp.installed && comp.version && (
                        <span className="text-xs text-slate-500">{comp.version}</span>
                      )}
                    </div>
                    <p className="text-xs text-slate-500 mt-0.5">{comp.detail}</p>
                  </div>
                  <div className="shrink-0">
                    {comp.installed ? (
                      <span className="text-xs px-2 py-1 rounded-full bg-green-500/20 text-green-400">
                        已安装
                      </span>
                    ) : comp.can_auto_install ? (
                      <span className="text-xs px-2 py-1 rounded-full bg-yellow-500/20 text-yellow-400">
                        可自动安装
                      </span>
                    ) : (
                      <span className="text-xs px-2 py-1 rounded-full bg-red-500/20 text-red-400">
                        需手动安装
                      </span>
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>

          {/* Actions */}
          {phase === 'ready' && (
            <div className="flex flex-col items-center gap-4 py-4">
              <div className="text-4xl">🎉</div>
              <p className="text-slate-300">所有必要组件已就绪！</p>
              <button
                onClick={() => navigate('/')}
                className="px-6 py-2.5 bg-blue-600 hover:bg-blue-500 text-white rounded-lg transition-colors"
              >
                返回首页
              </button>
            </div>
          )}

          {phase === 'done' && (
            <div className="flex flex-col items-center gap-4 py-4">
              <div className="text-4xl">✅</div>
              <p className="text-slate-300">安装完成！请重新检测确认。</p>
              <button
                onClick={handleRecheck}
                className="px-6 py-2.5 bg-blue-600 hover:bg-blue-500 text-white rounded-lg transition-colors"
              >
                重新检测
              </button>
            </div>
          )}

          {phase === 'error' && (
            <div className="flex flex-col items-center gap-4 py-4">
              {errorMsg && (
                <div className="w-full bg-red-500/10 border border-red-500/30 rounded-lg px-4 py-3 text-sm text-red-400">
                  {errorMsg}
                </div>
              )}
              <div className="flex gap-3">
                <button
                  onClick={handleInstall}
                  className="px-6 py-2.5 bg-blue-600 hover:bg-blue-500 text-white rounded-lg transition-colors"
                >
                  一键安装缺失组件
                </button>
                <button
                  onClick={handleRecheck}
                  className="px-6 py-2.5 bg-slate-800 hover:bg-slate-700 text-white rounded-lg transition-colors"
                >
                  重新检测
                </button>
              </div>
            </div>
          )}
        </>
      )}

      {/* Phase: Installing */}
      {phase === 'installing' && (
        <div className="space-y-4">
          <div className="flex items-center gap-3 text-blue-400">
            <div className="w-5 h-5 border-2 border-slate-700 border-t-blue-500 rounded-full animate-spin" />
            <span className="text-sm">正在安装组件，请稍候...</span>
          </div>

          <div className="bg-slate-900 rounded-xl border border-slate-800 overflow-hidden">
            <div className="px-4 py-3 border-b border-slate-800 bg-slate-900/50">
              <h3 className="text-sm font-semibold text-slate-300">安装日志</h3>
            </div>
            <div className="p-4 max-h-96 overflow-y-auto font-mono text-xs space-y-1">
              {progress.length === 0 ? (
                <p className="text-slate-500">等待安装开始...</p>
              ) : (
                progress.map((entry, i) => (
                  <div key={i} className={`flex gap-2 ${levelColors[entry.level] || 'text-slate-400'}`}>
                    <span className="shrink-0">{levelIcons[entry.level] || '•'}</span>
                    <span className="shrink-0 text-slate-600">
                      [{new Date(entry.time).toLocaleTimeString()}]
                    </span>
                    <span className="shrink-0 text-slate-500">[{entry.step}]</span>
                    <span>{entry.message}</span>
                  </div>
                ))
              )}
              <div ref={logEndRef} />
            </div>
          </div>
        </div>
      )}

      {/* Help section */}
      {phase !== 'installing' && phase !== 'ready' && (
        <div className="mt-6 bg-slate-900/50 rounded-xl border border-slate-800 p-4">
          <h3 className="text-sm font-semibold text-slate-300 mb-2">手动安装指南</h3>
          <ul className="text-xs text-slate-400 space-y-2">
            <li>
              <strong className="text-slate-300">WSL2：</strong>
              以管理员身份运行 PowerShell，执行{' '}
              <code className="px-1 py-0.5 rounded bg-slate-800 text-blue-400">
                wsl --install
              </code>
              ，安装完成后重启电脑。
            </li>
            <li>
              <strong className="text-slate-300">WebView2 Runtime：</strong>
              从{' '}
              <a
                href="https://developer.microsoft.com/microsoft-edge/webview2/"
                target="_blank"
                rel="noopener noreferrer"
                className="text-blue-400 hover:underline"
              >
                Microsoft 官网
              </a>{' '}
              下载并安装 Evergreen Bootstrapper。
            </li>
            <li>
              <strong className="text-slate-300">Containerd / Traefik / Cloudflared：</strong>
              点击上方"一键安装"按钮即可自动在 WSL2 内安装。
            </li>
          </ul>
        </div>
      )}
    </div>
  );
}
