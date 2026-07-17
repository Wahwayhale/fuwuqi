import { useState, useEffect, useRef } from 'react';
import useSWR, { mutate as mutateGlobal } from 'swr';
import { useParams, useNavigate } from 'react-router-dom';
import {
  api,
  JOBS_KEY,
  serviceRevisionsKey,
  type DeploymentRevision,
  type EndpointInfo,
  type EnvVar,
  type JobListResult,
  type Service,
} from '../api/client';

export function ServiceDetailPage() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const { data: service, mutate } = useSWR<Service>(
    id ? `/api/v1/services/${id}` : null,
    () => api.services.get(id!)
  );
  const { data: stats } = useSWR(
    id ? `/api/v1/services/${id}/stats` : null,
    () => api.services.stats(id!),
    { refreshInterval: 3000 }
  );
  const revisionsKey = id ? serviceRevisionsKey(id) : null;
  const {
    data: revisions,
    error: revisionsError,
    isLoading: revisionsLoading,
    mutate: mutateRevisions,
  } = useSWR<DeploymentRevision[]>(
    revisionsKey,
    () => api.revisions.list(id!)
  );
  const activeServiceJobsKey = id
    ? `/api/v1/jobs?limit=20&target_id=${encodeURIComponent(id)}&active=true`
    : null;
  const {
    data: jobList,
    isLoading: jobsLoading,
    mutate: mutateActiveJobs,
  } = useSWR<JobListResult>(
    activeServiceJobsKey,
    () => api.jobs.list(20, { targetId: id!, active: true }),
    {
      refreshInterval: 3000,
      revalidateOnFocus: true,
      refreshWhenHidden: false,
      refreshWhenOffline: false,
      dedupingInterval: 1000,
      keepPreviousData: true,
    }
  );
  const [rollbackRevisionId, setRollbackRevisionId] = useState<string | null>(null);
  const [rollbackJobId, setRollbackJobId] = useState<string | null>(null);
  const [rollbackNotice, setRollbackNotice] = useState<{
    tone: 'info' | 'success' | 'error';
    message: string;
  } | null>(null);

  const hasActiveServiceJob = jobList?.items.some(job =>
    job.target_id === id &&
    (job.type === 'deploy' || job.type === 'rollback') &&
    (job.state === 'queued' || job.state === 'running')
  ) ?? false;

  useEffect(() => {
    setRollbackRevisionId(null);
    setRollbackJobId(null);
    setRollbackNotice(null);
  }, [id]);

  useEffect(() => {
    if (!rollbackJobId) return;

    let disposed = false;
    let timerId: number | undefined;

    const poll = async () => {
      try {
        const job = await api.jobs.get(rollbackJobId);
        if (disposed) return;

        if (isTerminalJobState(job.state)) {
          await Promise.allSettled([
            mutate(),
            mutateRevisions(),
            mutateActiveJobs(),
            mutateGlobal(JOBS_KEY),
          ]);
          if (disposed) return;

          setRollbackNotice(job.state === 'succeeded'
            ? { tone: 'success', message: '版本回滚已完成。' }
            : {
                tone: 'error',
                message: job.error || job.message || `版本回滚${jobStateLabel(job.state)}。`,
              });
          setRollbackRevisionId(null);
          setRollbackJobId(null);
          return;
        }
      } catch (err: unknown) {
        if (disposed) return;
        setRollbackNotice({
          tone: 'error',
          message: `暂时无法获取回滚进度：${errorMessage(err)}`,
        });
      }

      timerId = window.setTimeout(poll, 1500);
    };

    void poll();

    return () => {
      disposed = true;
      if (timerId !== undefined) window.clearTimeout(timerId);
    };
  }, [mutate, mutateActiveJobs, mutateRevisions, rollbackJobId]);

  // --- SSE Log Streaming (F3) ---
  const [logs, setLogs] = useState<string>('');
  const [logPaused, setLogPaused] = useState(false);
  const logRef = useRef<HTMLPreElement>(null);
  const logEndRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!id || logPaused) return;
    const token = localStorage.getItem('homeserv_token') || '';
    const evtSource = new EventSource(`/api/v1/services/${id}/logs/stream?token=${encodeURIComponent(token)}`);

    evtSource.addEventListener('connected', () => {
      setLogs('');
    });
    evtSource.addEventListener('logs', (e) => {
      try {
        const data = JSON.parse(e.data) as string;
        setLogs(data);
      } catch {
        setLogs(e.data);
      }
    });
    evtSource.addEventListener('error', () => {
      // EventSource auto-reconnects; only log non-reconnect errors
      if (evtSource.readyState === EventSource.CLOSED) {
        setLogs(prev => prev + '\n[连接已断开]');
      }
    });

    return () => {
      evtSource.close();
    };
  }, [id, logPaused]);

  // Auto-scroll to bottom when logs update
  useEffect(() => {
    if (logEndRef.current) {
      logEndRef.current.scrollIntoView({ behavior: 'smooth' });
    }
  }, [logs]);

  // --- Environment Variables (F2) ---
  const { data: envVars, mutate: mutateEnv } = useSWR<EnvVar[]>(
    id ? `/api/v1/services/${id}/env` : null,
    () => api.services.env.list(id!)
  );
  const { data: endpoints, mutate: mutateEndpoints } = useSWR<EndpointInfo[]>('/api/v1/endpoints', () => api.endpoints.list());
  const [editingEnv, setEditingEnv] = useState<EnvVar | null>(null);
  const [showEnvEditor, setShowEnvEditor] = useState(false);

  // --- Webhook (F4) ---
  const [webhookSecret, setWebhookSecret] = useState('');
  const [showWebhookEditor, setShowWebhookEditor] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (service?.webhook_secret !== undefined) {
      setWebhookSecret(service.webhook_secret || '');
    }
  }, [service?.webhook_secret]);

  const handleSaveWebhook = async () => {
    if (!id) return;
    try {
      await api.webhook.update(id, webhookSecret);
      mutate();
      setShowWebhookEditor(false);
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleCopyWebhookURL = () => {
    if (!service?.webhook_url) return;
    const fullURL = window.location.origin + service.webhook_url;
    navigator.clipboard.writeText(fullURL);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  // --- Endpoint Creation (F5) ---
  const [newDomain, setNewDomain] = useState('');
  const [showEndpointForm, setShowEndpointForm] = useState(false);
  const [creatingEndpoint, setCreatingEndpoint] = useState(false);

  const handleCreateEndpoint = async () => {
    if (!id || !newDomain) return;
    setCreatingEndpoint(true);
    try {
      await api.endpoints.create(id, newDomain);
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
    if (!confirm('确定删除此域名绑定？')) return;
    try {
      await api.endpoints.delete(endpointId);
      mutateEndpoints();
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleSaveEnv = async (key: string, value: string, isSecret: boolean) => {
    if (!id) return;
    try {
      let result: { needs_redeploy: boolean };
      if (editingEnv) {
        result = await api.services.env.update(id, editingEnv.id, { key, value, is_secret: isSecret });
      } else {
        result = await api.services.env.create(id, { key, value, is_secret: isSecret });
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
    if (!id || !confirm('确定删除此环境变量？')) return;
    try {
      const result = await api.services.env.delete(id, varId);
      mutateEnv();
      if (result.needs_redeploy) {
        alert('环境变量已删除，重新部署服务后生效。');
      }
    } catch (err: any) {
      alert(err.message);
    }
  };

  // --- Edit Service (F1) ---
  const [showEdit, setShowEdit] = useState(false);

  const handleSaveEdit = async (data: Partial<Service>) => {
    if (!id) return;
    try {
      await api.services.update(id, data);
      mutate();
      setShowEdit(false);
    } catch (err: any) {
      alert(err.message);
    }
  };

  const handleRollback = async (revision: DeploymentRevision) => {
    if (
      !id ||
      revision.state !== 'superseded' ||
      !revision.image_tag.trim() ||
      rollbackRevisionId !== null ||
      hasActiveServiceJob ||
      jobsLoading
    ) return;

    if (!confirm(
      `确定回滚到版本 ${shortRevisionName(revision)}？\n\n` +
      '系统会先验证候选容器，正式切换时服务可能短暂中断。'
    )) return;

    setRollbackRevisionId(revision.id);
    setRollbackNotice({ tone: 'info', message: '正在提交版本回滚任务...' });
    try {
      const result = await api.revisions.rollback(id, revision.id);
      if (!result.job_id) throw new Error('回滚接口未返回任务 ID');

      setRollbackJobId(result.job_id);
      setRollbackNotice({ tone: 'info', message: '版本回滚任务执行中...' });
      void mutateGlobal(JOBS_KEY);
      void mutateActiveJobs();
    } catch (err: unknown) {
      setRollbackRevisionId(null);
      setRollbackJobId(null);
      setRollbackNotice({ tone: 'error', message: errorMessage(err) });
      void mutateGlobal(JOBS_KEY);
      void mutateActiveJobs();
    }
  };

  // --- Service Actions ---
  const handleAction = async (action: 'start' | 'stop' | 'restart' | 'delete') => {
    try {
      if (action === 'delete') {
        if (!confirm('确定删除此服务？此操作不可恢复。')) return;
        await api.services.delete(id!);
        navigate('/');
        return;
      }
      await api.services[action](id!);
      mutate();
    } catch (err: any) {
      alert(err.message);
    }
  };

  if (!service) {
    return <div className="p-6 text-slate-500">加载中...</div>;
  }

  const statusColors: Record<string, string> = {
    running: 'bg-green-500 text-green-400',
    deploying: 'bg-yellow-500 text-yellow-400',
    stopped: 'bg-slate-500 text-slate-400',
    error: 'bg-red-500 text-red-400',
    crashed: 'bg-red-500 text-red-400',
  };

  return (
    <div className="space-y-6 p-4 sm:p-6">
      {/* Header */}
      <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex min-w-0 items-center gap-3">
          <h2 className="min-w-0 break-words text-xl font-bold text-white sm:text-2xl">{service.name}</h2>
          <span className={`shrink-0 rounded-full px-2 py-0.5 text-xs font-medium ${statusColors[service.status] || 'bg-slate-600 text-slate-400'}`}>
            {service.status}
          </span>
        </div>
        <div className="flex flex-wrap gap-2">
          {service.status === 'running' && (
            <>
              <button onClick={() => handleAction('restart')} className="px-3 py-1.5 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors">
                重启
              </button>
              <button onClick={() => handleAction('stop')} className="px-3 py-1.5 bg-yellow-600 hover:bg-yellow-700 text-white rounded-lg text-sm transition-colors">
                停止
              </button>
            </>
          )}
          {service.status === 'stopped' && (
            <button onClick={() => handleAction('start')} className="px-3 py-1.5 bg-green-600 hover:bg-green-700 text-white rounded-lg text-sm transition-colors">
              启动
            </button>
          )}
          <button onClick={() => setShowEdit(true)} className="px-3 py-1.5 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors">
            编辑
          </button>
          <button onClick={() => handleAction('delete')} className="px-3 py-1.5 bg-red-600 hover:bg-red-700 text-white rounded-lg text-sm transition-colors">
            删除
          </button>
        </div>
      </div>

      {/* Info Cards */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4 lg:gap-4">
        <InfoCard label="类型" value={service.project_type} />
        <InfoCard label="版本" value={service.runtime_version} />
        <InfoCard label="端口" value={String(service.port)} />
        <InfoCard label="内存限制" value={`${service.memory_limit_mb} MB`} />
      </div>
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4 lg:gap-4">
        <InfoCard label="CPU 限制" value={`${service.cpu_limit || 1} 核`} />
        <InfoCard label="磁盘限制" value={`${service.disk_limit_gb || 5} GB`} />
        <InfoCard label="自动重启" value={service.auto_restart ? '开启' : '关闭'} />
        <InfoCard label="重启次数" value={String(service.restart_count || 0)} />
      </div>

      {/* Resource Usage */}
      {stats && (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
            <p className="text-sm text-slate-400">CPU 使用</p>
            <p className="text-2xl font-bold text-white">{stats.cpu?.toFixed(1) || 0}%</p>
          </div>
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
            <p className="text-sm text-slate-400">内存使用</p>
            <p className="text-2xl font-bold text-white">{stats.memory?.toFixed(0) || 0} MB</p>
          </div>
        </div>
      )}

      {/* Deployment revisions */}
      <section className="overflow-hidden rounded-lg border border-slate-800 bg-slate-900">
        <div className="flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <h3 className="text-sm font-medium text-slate-200">部署版本</h3>
            <p className="mt-0.5 text-xs text-slate-500">{revisions?.length || 0} 个版本</p>
          </div>
          {rollbackNotice && (
            <p
              role={rollbackNotice.tone === 'error' ? 'alert' : 'status'}
              className={`break-words text-xs ${rollbackNoticeClass(rollbackNotice.tone)}`}
            >
              {rollbackNotice.message}
            </p>
          )}
        </div>

        {revisionsLoading ? (
          <p className="border-t border-slate-800 px-4 py-6 text-center text-sm text-slate-500">加载版本中...</p>
        ) : revisionsError ? (
          <p className="border-t border-slate-800 px-4 py-6 text-center text-sm text-red-400">版本历史加载失败</p>
        ) : !revisions?.length ? (
          <p className="border-t border-slate-800 px-4 py-6 text-center text-sm text-slate-500">暂无部署版本</p>
        ) : (
          <div>
            {revisions.map(revision => {
              const stateMeta = revisionStateMeta(revision.state);
              const pendingThisRevision = rollbackRevisionId === revision.id;
              const imageUnavailable = !revision.image_tag.trim();
              const rollbackDisabled = imageUnavailable || jobsLoading || rollbackRevisionId !== null || hasActiveServiceJob;

              return (
                <article
                  key={revision.id}
                  className="border-t border-slate-800 px-4 py-4"
                >
                  <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className={`max-w-full break-all rounded px-2 py-0.5 text-xs font-medium ${stateMeta.className}`}>
                          {stateMeta.label}
                        </span>
                        <code
                          className="max-w-full truncate font-mono text-xs text-slate-400"
                          title={revision.source_commit || undefined}
                        >
                          {revision.source_commit ? revision.source_commit.slice(0, 7) : '无提交记录'}
                        </code>
                      </div>

                      <code
                        className="mt-2 block max-w-full truncate font-mono text-sm text-slate-200"
                        title={revision.image_tag || undefined}
                      >
                        {revision.image_tag || '镜像信息不可用'}
                      </code>

                      <div className="mt-2 flex flex-col gap-1 text-xs text-slate-500 sm:flex-row sm:flex-wrap sm:gap-x-4">
                        <time>创建于 {formatRevisionTime(revision.created_at)}</time>
                        {revision.activated_at && (
                          <time>激活于 {formatRevisionTime(revision.activated_at)}</time>
                        )}
                      </div>

                      {revision.health_message && (
                        <p className="mt-2 break-words text-xs text-slate-400">
                          {revision.health_message}
                        </p>
                      )}
                    </div>

                    {revision.state === 'superseded' && (
                      <button
                        type="button"
                        onClick={() => handleRollback(revision)}
                        disabled={rollbackDisabled}
                        aria-busy={pendingThisRevision}
                        title={rollbackDisabled && !pendingThisRevision
                          ? imageUnavailable
                            ? '该版本没有可用的镜像记录'
                            : jobsLoading
                              ? '正在检查任务状态'
                              : '该服务有部署或回滚任务正在进行'
                          : undefined}
                        className="h-8 shrink-0 rounded-md border border-blue-500/50 px-3 text-xs font-medium text-blue-300 transition-colors hover:border-blue-400 hover:bg-blue-500/10 disabled:cursor-not-allowed disabled:border-slate-700 disabled:text-slate-600"
                      >
                        {pendingThisRevision
                          ? rollbackJobId ? '回滚中...' : '提交中...'
                          : imageUnavailable ? '镜像不可用'
                          : jobsLoading ? '检查中...'
                          : rollbackDisabled ? '任务进行中' : '回滚'}
                      </button>
                    )}
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      {/* Public Address / Custom Domain (F5) */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <div className="flex items-center justify-between mb-3">
          <h3 className="text-sm font-medium text-slate-400">公网访问 / 自定义域名</h3>
          <button
            onClick={() => setShowEndpointForm(!showEndpointForm)}
            className="px-3 py-1 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-xs transition-colors"
          >
            + 绑定域名
          </button>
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
        {endpoints && endpoints.filter(e => e.service_id === id).length > 0 ? (
          <div className="space-y-2">
            {endpoints.filter(e => e.service_id === id).map((ep) => (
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
                    <span className={ep.ssl_status === 'active' ? 'text-green-400' : 'text-yellow-400'}>
                      SSL: {ep.ssl_status === 'active' ? '✓' : '⏳'}
                    </span>
                  </div>
                </div>
                <button
                  onClick={() => handleDeleteEndpoint(ep.id)}
                  className="self-end px-2 py-0.5 text-xs text-red-400 hover:text-red-300 sm:self-auto"
                >
                  删除
                </button>
              </div>
            ))}
          </div>
        ) : (
          <p className="text-sm text-slate-500 text-center py-2">暂无绑定域名</p>
        )}
      </div>

      {/* Webhook (F4) */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <div className="flex items-center justify-between mb-3">
          <h3 className="text-sm font-medium text-slate-400">Webhook 自动部署</h3>
          <button
            onClick={() => setShowWebhookEditor(!showWebhookEditor)}
            className="px-3 py-1 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-xs transition-colors"
          >
            {service.webhook_secret ? '修改密钥' : '设置密钥'}
          </button>
        </div>
        {service.webhook_secret ? (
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
              <button onClick={() => { setShowWebhookEditor(false); setWebhookSecret(service.webhook_secret || ''); }} className="px-3 py-1 text-xs text-slate-400 hover:text-white">取消</button>
              <button onClick={handleSaveWebhook} className="px-3 py-1 text-xs bg-blue-600 hover:bg-blue-700 text-white rounded transition-colors">保存</button>
            </div>
          </div>
        )}
      </div>

      {/* Environment Variables (F2) */}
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

      {/* Logs (F3 - SSE Streaming) */}
      <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
        <div className="flex items-center justify-between mb-2">
          <h3 className="text-sm font-medium text-slate-400">日志（实时流式）</h3>
          <button
            onClick={() => setLogPaused(!logPaused)}
            className="px-2 py-0.5 text-xs text-slate-400 hover:text-white transition-colors"
          >
            {logPaused ? '▶ 继续' : '⏸ 暂停'}
          </button>
        </div>
        <pre ref={logRef} className="bg-slate-950 rounded-lg p-3 text-xs text-slate-300 overflow-auto max-h-96 font-mono">
          {logs || '等待日志...'}
          <div ref={logEndRef} />
        </pre>
      </div>

      {/* Edit Dialog (F1) */}
      {showEdit && (
        <EditServiceDialog
          service={service}
          onSave={handleSaveEdit}
          onCancel={() => setShowEdit(false)}
        />
      )}
    </div>
  );
}

// --- Edit Service Dialog (F1) ---

function EditServiceDialog({ service, onSave, onCancel }: {
  service: Service;
  onSave: (data: Partial<Service>) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(service.name);
  const [memoryMB, setMemoryMB] = useState(service.memory_limit_mb);
  const [cpuLimit, setCpuLimit] = useState(service.cpu_limit || 1);
  const [autoRestart, setAutoRestart] = useState(service.auto_restart ?? true);

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onClick={onCancel}>
      <div className="max-h-[calc(100dvh-2rem)] w-full max-w-md space-y-4 overflow-y-auto rounded-xl border border-slate-700 bg-slate-900 p-4 sm:p-6" onClick={e => e.stopPropagation()}>
        <h3 className="text-lg font-medium text-white">编辑服务配置</h3>

        <div>
          <label className="block text-sm text-slate-400 mb-1">服务名称</label>
          <input
            type="text"
            value={name}
            onChange={e => setName(e.target.value)}
            className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
          />
        </div>

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <div>
            <label className="block text-sm text-slate-400 mb-1">内存 (MB)</label>
            <input
              type="number"
              min={64}
              max={32768}
              value={memoryMB}
              onChange={e => setMemoryMB(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">磁盘 (GB)</label>
            <input
              type="number"
              value={service.disk_limit_gb || 5}
              disabled
              className="w-full px-3 py-2 bg-slate-800/60 border border-slate-700 rounded-lg text-slate-500 cursor-not-allowed"
            />
            <p className="mt-1 text-xs text-slate-500">重新部署时可修改</p>
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">CPU 核数</label>
            <input
              type="number"
              step="0.5"
              min={0.1}
              max={64}
              value={cpuLimit}
              onChange={e => setCpuLimit(Number(e.target.value))}
              className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm text-slate-400 mb-1">端口</label>
            <input
              type="number"
              value={service.port}
              disabled
              className="w-full px-3 py-2 bg-slate-800/60 border border-slate-700 rounded-lg text-slate-500 cursor-not-allowed"
            />
            <p className="mt-1 text-xs text-slate-500">重新部署时可修改</p>
          </div>
        </div>

        <div className="flex items-center gap-2">
          <input
            type="checkbox"
            id="autoRestart"
            checked={autoRestart}
            onChange={e => setAutoRestart(e.target.checked)}
            className="w-4 h-4 accent-blue-600"
          />
          <label htmlFor="autoRestart" className="text-sm text-slate-300">异常自动重启（最多3次）</label>
        </div>

        <div className="bg-blue-500/10 border border-blue-500/30 rounded-lg p-2">
          <p className="text-xs text-blue-300">内存与 CPU 保存后立即应用到现有容器。</p>
        </div>

        <div className="flex gap-2 justify-end">
          <button onClick={onCancel} className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors">
            取消
          </button>
          <button
            onClick={() => onSave({ name, memory_limit_mb: memoryMB, cpu_limit: cpuLimit, auto_restart: autoRestart })}
            className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
          >
            保存
          </button>
        </div>
      </div>
    </div>
  );
}

// --- Environment Variable Editor (F2) ---

function EnvVarEditor({ envVar, onSave, onCancel }: {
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

const revisionStates: Record<string, { label: string; className: string }> = {
  building: { label: '构建中', className: 'bg-blue-500/15 text-blue-300' },
  candidate: { label: '健康检查中', className: 'bg-cyan-500/15 text-cyan-300' },
  active: { label: '当前版本', className: 'bg-emerald-500/15 text-emerald-300' },
  superseded: { label: '历史版本', className: 'bg-slate-700 text-slate-300' },
  failed: { label: '部署失败', className: 'bg-red-500/15 text-red-300' },
};

function revisionStateMeta(state: string) {
  return revisionStates[state] || {
    label: state ? `未知状态 (${state})` : '未知状态',
    className: 'bg-amber-500/15 text-amber-300',
  };
}

function rollbackNoticeClass(tone: 'info' | 'success' | 'error') {
  if (tone === 'success') return 'text-emerald-400';
  if (tone === 'error') return 'text-red-400';
  return 'text-blue-400';
}

function isTerminalJobState(state: string) {
  return state === 'succeeded' ||
    state === 'failed' ||
    state === 'canceled' ||
    state === 'interrupted';
}

function jobStateLabel(state: string) {
  const labels: Record<string, string> = {
    failed: '失败',
    canceled: '已取消',
    interrupted: '已中断',
  };
  return labels[state] || '未完成';
}

function shortRevisionName(revision: DeploymentRevision) {
  return revision.source_commit
    ? revision.source_commit.slice(0, 7)
    : revision.id.slice(0, 8);
}

function formatRevisionTime(value?: string | null) {
  if (!value) return '-';
  const normalized = value.includes('T') ? value : `${value.replace(' ', 'T')}Z`;
  const date = new Date(normalized);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : '请求失败，请稍后重试';
}

// --- Info Card ---

function InfoCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-xl border border-slate-800 bg-slate-900 p-3 sm:p-4">
      <p className="text-sm text-slate-400">{label}</p>
      <p className="break-words text-base font-medium text-white sm:text-lg">{value}</p>
    </div>
  );
}
