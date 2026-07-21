import { useState, useCallback, useEffect, useRef } from 'react';
import { Link } from 'react-router-dom';
import { mutate } from 'swr';
import { api, JOBS_KEY, type ScanResult } from '../api/client';

type Step = 'source' | 'confirm' | 'deploying' | 'done';
type Source = 'upload' | 'git';

interface DeployLog {
  time: string;
  step: string;
  message: string;
  level: string;
}

export function DeployPage() {
  const [step, setStep] = useState<Step>('source');
  const [source, setSource] = useState<Source>('upload');
  const [scanResult, setScanResult] = useState<ScanResult | null>(null);
  const [serviceName, setServiceName] = useState('');
  const [memoryMB, setMemoryMB] = useState(512);
  const [diskGB, setDiskGB] = useState(5);
  const [cpuLimit, setCpuLimit] = useState(1);
  const [port, setPort] = useState(3000);
  const [projectType, setProjectType] = useState('');
  const [runtimeVersion, setRuntimeVersion] = useState('');
  const [healthType, setHealthType] = useState<'tcp' | 'http'>('tcp');
  const [healthPath, setHealthPath] = useState('/');
  const [healthExpectedStatus, setHealthExpectedStatus] = useState(200);
  const [healthTimeoutSeconds, setHealthTimeoutSeconds] = useState(3);
  const [healthIntervalSeconds, setHealthIntervalSeconds] = useState(30);
  const [healthFailureThreshold, setHealthFailureThreshold] = useState(3);
  const [error, setError] = useState('');
  const [serviceId, setServiceId] = useState('');
  const [dragOver, setDragOver] = useState(false);
  const [uploading, setUploading] = useState(false);

  // Git import
  const [gitUrl, setGitUrl] = useState('');
  const [gitBranch, setGitBranch] = useState('main');
  const [gitLoading, setGitLoading] = useState(false);

  // Deploy logs
  const [deployLogs, setDeployLogs] = useState<DeployLog[]>([]);
  const logEndRef = useRef<HTMLDivElement>(null);

  const handleFile = useCallback(async (file: File) => {
    setError('');
    setUploading(true);
    try {
      const result = await api.projects.upload(file);
      setScanResult(result);
      setPort(result.port);
      setProjectType(result.type);
      setRuntimeVersion(result.version);
      setServiceName(file.name.replace(/\.(zip|tar\.gz|gz)$/, ''));
      setStep('confirm');
    } catch (err: any) {
      setError(err.message);
    } finally {
      setUploading(false);
    }
  }, []);

  const handleDrop = useCallback((e: React.DragEvent) => {
    e.preventDefault();
    setDragOver(false);
    const file = e.dataTransfer.files[0];
    if (file) handleFile(file);
  }, [handleFile]);

  const handleGitImport = async () => {
    if (!gitUrl) { setError('请输入 Git 仓库地址'); return; }
    setError('');
    setGitLoading(true);
    try {
      const result = await api.projects.gitImport(gitUrl, gitBranch);
      setScanResult(result);
      setPort(result.port);
      setProjectType(result.type);
      setRuntimeVersion(result.version);
      const repoName = gitUrl.split('/').pop()?.replace(/\.git$/, '') || 'service';
      setServiceName(repoName);
      setStep('confirm');
    } catch (err: any) {
      setError(err.message);
    } finally {
      setGitLoading(false);
    }
  };

  const handleDeploy = async () => {
    if (!serviceName) { setError('请输入服务名称'); return; }
    setStep('deploying');
    setError('');
    setDeployLogs([]);
    try {
      const result = await api.services.create({
        name: serviceName,
        project_source: source,
        project_type: projectType || scanResult?.type || 'unknown',
        runtime_version: runtimeVersion || scanResult?.version || 'latest',
        port,
        memory_limit_mb: memoryMB,
        disk_limit_gb: diskGB,
        cpu_limit: cpuLimit,
        git_url: source === 'git' ? gitUrl : undefined,
        git_branch: source === 'git' ? gitBranch : undefined,
        project_path: scanResult?.project_dir,
        health_check_type: healthType,
        health_check_path: healthPath,
        health_check_expected_status: healthExpectedStatus,
        health_check_timeout_seconds: healthTimeoutSeconds,
        health_check_interval_seconds: healthIntervalSeconds,
        health_check_failure_threshold: healthFailureThreshold,
      });
      setServiceId(result.id);
      void mutate(JOBS_KEY);
      // Start SSE listener for deploy progress
      listenDeployProgress(result.id, result.job_id);
    } catch (err: any) {
      setError(err.message);
      setStep('confirm');
    }
  };

  const listenDeployProgress = (id: string, jobId: string) => {
    const token = localStorage.getItem('homeserv_token') || '';
    const params = new URLSearchParams({ token, job_id: jobId });
    const evtSource = new EventSource(`/api/v1/services/${id}/deploy/stream?${params.toString()}`);

    evtSource.addEventListener('progress', (e) => {
      try {
        const data = JSON.parse(e.data) as DeployLog;
        setDeployLogs(prev => [...prev, data]);
      } catch {}
    });

    evtSource.addEventListener('done', () => {
      evtSource.close();
      setStep('done');
    });

    evtSource.addEventListener('error', () => {
      if (evtSource.readyState === EventSource.CLOSED) {
        evtSource.close();
        // Check service status
        setTimeout(async () => {
          try {
            const svc = await api.services.get(id);
            if (svc.status === 'running' || svc.status === 'error') {
              setStep('done');
            }
          } catch {}
        }, 2000);
      }
    });
  };

  useEffect(() => {
    if (logEndRef.current) {
      logEndRef.current.scrollIntoView({ behavior: 'smooth' });
    }
  }, [deployLogs]);

  const typeLabels: Record<string, string> = {
    nodejs: 'Node.js',
    python: 'Python',
    java: 'Java',
    go: 'Go',
    docker: 'Docker',
    static: '静态网站',
    unknown: '未知',
  };

  const resetAll = () => {
    setStep('source');
    setScanResult(null);
    setServiceName('');
    setGitUrl('');
    setGitBranch('main');
    setDeployLogs([]);
    setError('');
    setHealthType('tcp');
    setHealthPath('/');
    setHealthExpectedStatus(200);
    setHealthTimeoutSeconds(3);
    setHealthIntervalSeconds(30);
    setHealthFailureThreshold(3);
  };

  return (
    <div className="p-6 max-w-2xl mx-auto">
      <h2 className="text-2xl font-bold text-white mb-6">部署新服务</h2>

      {step === 'source' && (
        <div className="space-y-4">
          {/* Source tabs */}
          <div className="flex gap-2">
            <button
              onClick={() => setSource('upload')}
              className={`flex-1 px-4 py-2 rounded-lg text-sm font-medium transition-colors ${
                source === 'upload' ? 'bg-blue-600 text-white' : 'bg-slate-800 text-slate-400 hover:bg-slate-700'
              }`}
            >
              📁 上传文件
            </button>
            <button
              onClick={() => setSource('git')}
              className={`flex-1 px-4 py-2 rounded-lg text-sm font-medium transition-colors ${
                source === 'git' ? 'bg-blue-600 text-white' : 'bg-slate-800 text-slate-400 hover:bg-slate-700'
              }`}
            >
              🔗 Git 导入
            </button>
          </div>

          {source === 'upload' && (
            <div
              onDrop={handleDrop}
              onDragOver={(e) => { e.preventDefault(); setDragOver(true); }}
              onDragLeave={() => setDragOver(false)}
              className={`border-2 border-dashed rounded-xl p-12 text-center transition-colors ${
                dragOver ? 'border-blue-500 bg-blue-500/10' : 'border-slate-700 bg-slate-900'
              }`}
            >
              {uploading ? (
                <>
                  <div className="inline-block w-8 h-8 border-3 border-blue-500 border-t-transparent rounded-full animate-spin mb-3" />
                  <p className="text-sm text-slate-400">上传并识别中...</p>
                </>
              ) : (
                <>
                  <div className="text-4xl mb-4">📁</div>
                  <p className="text-lg text-slate-300 mb-2">拖拽项目文件到此处</p>
                  <p className="text-sm text-slate-500 mb-4">支持 .zip 和 .tar.gz 格式</p>
                  <label className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm font-medium cursor-pointer transition-colors">
                    选择文件
                    <input
                      type="file"
                      accept=".zip,.tar.gz,.gz"
                      className="hidden"
                      onChange={(e) => {
                        const file = e.target.files?.[0];
                        if (file) handleFile(file);
                      }}
                    />
                  </label>
                </>
              )}
              {error && <p className="text-red-400 text-sm mt-4">{error}</p>}
            </div>
          )}

          {source === 'git' && (
            <div className="bg-slate-900 rounded-xl border border-slate-800 p-6 space-y-4">
              <div>
                <label className="block text-sm text-slate-400 mb-1">Git 仓库地址</label>
                <input
                  type="text"
                  value={gitUrl}
                  onChange={(e) => setGitUrl(e.target.value)}
                  placeholder="https://github.com/user/repo.git"
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="block text-sm text-slate-400 mb-1">分支</label>
                <input
                  type="text"
                  value={gitBranch}
                  onChange={(e) => setGitBranch(e.target.value)}
                  placeholder="main"
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
              {error && <p className="text-red-400 text-sm">{error}</p>}
              <button
                onClick={handleGitImport}
                disabled={gitLoading || !gitUrl}
                className="w-full py-2 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white rounded-lg text-sm font-medium transition-colors"
              >
                {gitLoading ? '克隆并识别中...' : '导入并识别'}
              </button>
            </div>
          )}
        </div>
      )}

      {step === 'confirm' && (
        <div className="space-y-6">
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
            <h3 className="text-sm text-slate-400 mb-2">项目识别结果</h3>
            <div className="flex items-center gap-4 flex-wrap">
              <span className="px-3 py-1 bg-blue-600/20 text-blue-400 rounded-full text-sm font-medium">
                {typeLabels[projectType || scanResult?.type || 'unknown'] || projectType}
              </span>
              <span className="text-sm text-slate-500">版本 {runtimeVersion || scanResult?.version}</span>
              <span className="text-sm text-slate-500">推荐端口 {scanResult?.port}</span>
              {scanResult && <span className="text-sm text-slate-500">置信度 {(scanResult.confidence * 100).toFixed(0)}%</span>}
            </div>
          </div>

          <div className="space-y-4">
            <div>
              <label className="block text-sm text-slate-400 mb-1">服务名称</label>
              <input
                type="text"
                value={serviceName}
                onChange={(e) => setServiceName(e.target.value)}
                className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
              />
            </div>

            <div className="grid grid-cols-2 gap-4">
              <div>
                <label className="block text-sm text-slate-400 mb-1">项目类型（可手动覆盖）</label>
                <select
                  value={projectType || scanResult?.type || 'unknown'}
                  onChange={(e) => setProjectType(e.target.value)}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                >
                  {Object.entries(typeLabels).map(([k, v]) => (
                    <option key={k} value={k}>{v}</option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block text-sm text-slate-400 mb-1">运行时版本</label>
                <input
                  type="text"
                  value={runtimeVersion || scanResult?.version || ''}
                  onChange={(e) => setRuntimeVersion(e.target.value)}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
              <div>
                <label className="block text-sm text-slate-400 mb-1">内存 (MB)</label>
                <input
                  type="number"
                  value={memoryMB}
                  onChange={(e) => setMemoryMB(Number(e.target.value))}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="block text-sm text-slate-400 mb-1">磁盘 (GB)</label>
                <input
                  type="number"
                  value={diskGB}
                  onChange={(e) => setDiskGB(Number(e.target.value))}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="block text-sm text-slate-400 mb-1">CPU 核数</label>
                <input
                  type="number"
                  step="0.5"
                  value={cpuLimit}
                  onChange={(e) => setCpuLimit(Number(e.target.value))}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="block text-sm text-slate-400 mb-1">端口</label>
                <input
                  type="number"
                  value={port}
                  onChange={(e) => setPort(Number(e.target.value))}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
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
                      value={healthExpectedStatus}
                      onChange={e => setHealthExpectedStatus(Number(e.target.value))}
                      className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none"
                    />
                  </div>
                </div>
              )}

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                <div>
                  <label className="mb-1 block text-sm text-slate-400">超时（秒）</label>
                  <input type="number" min={1} max={30} value={healthTimeoutSeconds} onChange={e => setHealthTimeoutSeconds(Number(e.target.value))} className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none" />
                </div>
                <div>
                  <label className="mb-1 block text-sm text-slate-400">间隔（秒）</label>
                  <input type="number" min={5} max={300} value={healthIntervalSeconds} onChange={e => setHealthIntervalSeconds(Number(e.target.value))} className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none" />
                </div>
                <div>
                  <label className="mb-1 block text-sm text-slate-400">失败阈值</label>
                  <input type="number" min={1} max={10} value={healthFailureThreshold} onChange={e => setHealthFailureThreshold(Number(e.target.value))} className="w-full rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-white focus:border-blue-500 focus:outline-none" />
                </div>
              </div>
            </fieldset>
          </div>

          {error && <p className="text-red-400 text-sm">{error}</p>}

          <div className="flex gap-3">
            <button
              onClick={resetAll}
              className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors"
            >
              返回
            </button>
            <button
              onClick={handleDeploy}
              className="px-6 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm font-medium transition-colors"
            >
              开始部署
            </button>
          </div>
        </div>
      )}

      {step === 'deploying' && (
        <div className="space-y-4">
          <div className="text-center py-4">
            <div className="inline-block w-10 h-10 border-4 border-blue-500 border-t-transparent rounded-full animate-spin mb-3" />
            <p className="text-lg text-white">正在部署...</p>
            <p className="text-sm text-slate-500 mt-1">构建镜像并启动容器，请稍候</p>
          </div>

          {/* Deploy progress logs */}
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
            <h3 className="text-sm font-medium text-slate-400 mb-2">部署日志</h3>
            <div className="bg-slate-950 rounded-lg p-3 max-h-80 overflow-auto font-mono text-xs space-y-1">
              {deployLogs.length === 0 && <p className="text-slate-600">等待日志...</p>}
              {deployLogs.map((log, i) => (
                <div key={i} className="flex gap-2">
                  <span className="text-slate-600 shrink-0">{new Date(log.time).toLocaleTimeString()}</span>
                  <span className={`shrink-0 font-bold ${
                    log.level === 'error' ? 'text-red-400' :
                    log.level === 'success' ? 'text-green-400' :
                    log.level === 'warn' ? 'text-yellow-400' :
                    'text-blue-400'
                  }`}>[{log.step}]</span>
                  <span className={`whitespace-pre-wrap ${
                    log.level === 'error' ? 'text-red-300' :
                    log.level === 'success' ? 'text-green-300' :
                    log.level === 'warn' ? 'text-yellow-300' :
                    'text-slate-300'
                  }`}>{log.message}</span>
                </div>
              ))}
              <div ref={logEndRef} />
            </div>
          </div>
        </div>
      )}

      {step === 'done' && (
        <div className="space-y-4">
          <div className="text-center py-8">
            {deployLogs.some(l => l.level === 'error') ? (
              <>
                <div className="text-5xl mb-4">❌</div>
                <p className="text-lg text-white mb-2">部署失败</p>
                <p className="text-sm text-slate-500 mb-6">请检查下方日志了解详情</p>
              </>
            ) : (
              <>
                <div className="text-5xl mb-4">✅</div>
                <p className="text-lg text-white mb-2">部署成功！</p>
                <p className="text-sm text-slate-500 mb-6">服务 <strong className="text-white">{serviceName}</strong> 已创建并运行</p>
              </>
            )}
            <div className="flex gap-3 justify-center">
              <Link
                to={`/service/${serviceId}`}
                className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
              >
                查看详情
              </Link>
              <button
                onClick={resetAll}
                className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors"
              >
                继续部署
              </button>
            </div>
          </div>

          {/* Show deploy logs on done page too */}
          {deployLogs.length > 0 && (
            <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
              <h3 className="text-sm font-medium text-slate-400 mb-2">部署日志</h3>
              <div className="bg-slate-950 rounded-lg p-3 max-h-60 overflow-auto font-mono text-xs space-y-1">
                {deployLogs.map((log, i) => (
                  <div key={i} className="flex gap-2">
                    <span className="text-slate-600 shrink-0">{new Date(log.time).toLocaleTimeString()}</span>
                    <span className={`shrink-0 font-bold ${
                      log.level === 'error' ? 'text-red-400' :
                      log.level === 'success' ? 'text-green-400' :
                      log.level === 'warn' ? 'text-yellow-400' :
                      'text-blue-400'
                    }`}>[{log.step}]</span>
                    <span className={`whitespace-pre-wrap ${
                      log.level === 'error' ? 'text-red-300' :
                      log.level === 'success' ? 'text-green-300' :
                      log.level === 'warn' ? 'text-yellow-300' :
                      'text-slate-300'
                    }`}>{log.message}</span>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
