import { useEffect, useState } from 'react';
import useSWR, { mutate as mutateGlobal } from 'swr';
import {
  api,
  JOBS_KEY,
  serviceRevisionsKey,
  type DeploymentRevision,
  type JobListResult,
} from '../../api/client';
import {
  errorMessage,
  formatRevisionTime,
  isTerminalJobState,
  jobStateLabel,
  revisionStateMeta,
  rollbackNoticeClass,
  shortRevisionName,
} from './helpers';

export function RevisionsSection({ serviceId, onRollbackSettled }: {
  serviceId: string;
  onRollbackSettled: () => void;
}) {
  const {
    data: revisions,
    error: revisionsError,
    isLoading: revisionsLoading,
    mutate: mutateRevisions,
  } = useSWR<DeploymentRevision[]>(
    serviceRevisionsKey(serviceId),
    () => api.revisions.list(serviceId)
  );
  const {
    data: jobList,
    isLoading: jobsLoading,
    mutate: mutateActiveJobs,
  } = useSWR<JobListResult>(
    `/api/v1/jobs?limit=20&target_id=${encodeURIComponent(serviceId)}&active=true`,
    () => api.jobs.list(20, { targetId: serviceId, active: true }),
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
    job.target_id === serviceId &&
    (job.type === 'deploy' || job.type === 'rollback') &&
    (job.state === 'queued' || job.state === 'running')
  ) ?? false;

  useEffect(() => {
    setRollbackRevisionId(null);
    setRollbackJobId(null);
    setRollbackNotice(null);
  }, [serviceId]);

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
            mutateRevisions(),
            mutateActiveJobs(),
            mutateGlobal(JOBS_KEY),
          ]);
          onRollbackSettled();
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
  }, [mutateActiveJobs, mutateRevisions, onRollbackSettled, rollbackJobId]);

  const handleRollback = async (revision: DeploymentRevision) => {
    if (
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
      const result = await api.revisions.rollback(serviceId, revision.id);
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

  return (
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
  );
}
