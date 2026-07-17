import { useEffect, useRef, useState } from 'react';
import useSWR from 'swr';
import { api, JOBS_KEY, type JobInfo, type JobListResult, type JobState } from '../api/client';

const stateLabels: Record<JobState, string> = {
  queued: '等待执行',
  running: '执行中',
  succeeded: '已完成',
  failed: '执行失败',
  canceled: '已取消',
  interrupted: '已中断',
};

const typeLabels: Record<string, string> = {
  deploy: '部署',
  rollback: '版本回滚',
  backup: '备份',
  restore: '恢复',
  update: '系统更新',
};

export function TaskCenter() {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const [open, setOpen] = useState(false);
  const [pendingActionId, setPendingActionId] = useState<string | null>(null);
  const { data, mutate } = useSWR<JobListResult>(JOBS_KEY, () => api.jobs.list(20), {
    refreshInterval: latest => latest?.active_count ? 1500 : 15000,
    revalidateOnFocus: true,
    refreshWhenHidden: false,
    refreshWhenOffline: false,
    dedupingInterval: 1000,
    keepPreviousData: true,
  });

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open && !dialog.open) dialog.showModal();
    if (!open && dialog.open) dialog.close();
  }, [open]);

  const handleCancel = async (job: JobInfo) => {
    setPendingActionId(job.id);
    try {
      await api.jobs.cancel(job.id);
      await mutate();
    } catch (err: any) {
      alert(err.message);
    } finally {
      setPendingActionId(null);
    }
  };

  const jobs = data?.items || [];

  return (
    <>
      <div className="border-t border-slate-800 p-2">
        <button
          type="button"
          onClick={() => setOpen(true)}
          className="flex h-9 w-full items-center justify-between rounded-md px-3 text-sm text-slate-400 transition-colors hover:bg-slate-800 hover:text-slate-200"
        >
          <span>任务中心</span>
          {!!data?.active_count && (
            <span className="min-w-5 rounded-full bg-blue-600 px-1.5 py-0.5 text-center text-xs text-white">
              {data.active_count}
            </span>
          )}
        </button>
      </div>

      <dialog
        ref={dialogRef}
        onClose={() => setOpen(false)}
        className="m-0 ml-auto h-dvh max-h-none w-full max-w-none bg-slate-950 p-0 text-slate-100 backdrop:bg-black/60 sm:w-[380px]"
      >
        <div className="flex h-full flex-col border-l border-slate-800">
          <header className="flex h-14 shrink-0 items-center justify-between border-b border-slate-800 px-4">
            <div>
              <h2 className="text-sm font-semibold text-white">任务中心</h2>
              <p className="text-xs text-slate-500">{data?.active_count || 0} 个任务进行中</p>
            </div>
            <button
              type="button"
              onClick={() => setOpen(false)}
              title="关闭"
              aria-label="关闭任务中心"
              className="flex h-8 w-8 items-center justify-center text-xl text-slate-400 hover:text-white"
            >
              ×
            </button>
          </header>

          <div className="flex-1 overflow-y-auto pb-[env(safe-area-inset-bottom)]">
            {jobs.length === 0 ? (
              <p className="px-4 py-10 text-center text-sm text-slate-500">暂无任务</p>
            ) : (
              jobs.map(job => (
                <JobRow
                  key={job.id}
                  job={job}
                  canceling={pendingActionId === job.id}
                  onCancel={() => handleCancel(job)}
                />
              ))
            )}
          </div>
        </div>
      </dialog>
    </>
  );
}

function JobRow({
  job,
  canceling,
  onCancel,
}: {
  job: JobInfo;
  canceling: boolean;
  onCancel: () => void;
}) {
  const active = job.state === 'queued' || job.state === 'running';
  const switching = active && !job.cancelable;
  const statusLabel = job.cancel_requested && active
    ? '正在取消'
    : switching
      ? '正在切换'
      : (stateLabels[job.state] || '未知状态');
  const statusColor = job.state === 'failed' || job.state === 'interrupted'
    ? 'text-red-400'
    : job.state === 'succeeded'
      ? 'text-emerald-400'
      : job.state === 'canceled'
        ? 'text-slate-500'
        : 'text-blue-400';

  return (
    <article className="border-b border-slate-800 px-4 py-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="text-sm font-medium text-white">
            {typeLabels[job.type] || '任务'}
            {job.target_id && <span className="ml-2 font-mono text-xs text-slate-500">{job.target_id.slice(0, 8)}</span>}
          </p>
          <p className="mt-1 truncate text-xs text-slate-400">{job.message || job.stage || statusLabel}</p>
        </div>
        <span className={`shrink-0 text-xs ${statusColor}`}>{statusLabel}</span>
      </div>

      {active && (
        <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-slate-800">
          <div
            className="h-full bg-blue-500 transition-[width] duration-300"
            style={{ width: `${Math.max(2, Math.min(100, job.progress || 0))}%` }}
          />
        </div>
      )}

      {job.error && <p className="mt-2 break-words text-xs text-red-400">{job.error}</p>}

      <div className="mt-3 flex items-center justify-between text-xs text-slate-600">
        <time>{formatTime(job.updated_at || job.created_at)}</time>
        {active && job.cancelable && (
          <button
            type="button"
            onClick={onCancel}
            disabled={canceling || job.cancel_requested}
            className="text-red-400 hover:text-red-300 disabled:cursor-not-allowed disabled:opacity-50"
          >
            {canceling ? '提交中' : job.cancel_requested ? '取消中' : '取消'}
          </button>
        )}
      </div>
    </article>
  );
}

function formatTime(value: string) {
  const date = new Date(value.includes('T') ? value : value.replace(' ', 'T') + 'Z');
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString();
}
