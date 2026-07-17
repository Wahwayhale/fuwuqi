import { type DeploymentRevision } from '../../api/client';

export const revisionStates: Record<string, { label: string; className: string }> = {
  building: { label: '构建中', className: 'bg-blue-500/15 text-blue-300' },
  candidate: { label: '健康检查中', className: 'bg-cyan-500/15 text-cyan-300' },
  active: { label: '当前版本', className: 'bg-emerald-500/15 text-emerald-300' },
  superseded: { label: '历史版本', className: 'bg-slate-700 text-slate-300' },
  failed: { label: '部署失败', className: 'bg-red-500/15 text-red-300' },
};

export function revisionStateMeta(state: string) {
  return revisionStates[state] || {
    label: state ? `未知状态 (${state})` : '未知状态',
    className: 'bg-amber-500/15 text-amber-300',
  };
}

export function rollbackNoticeClass(tone: 'info' | 'success' | 'error') {
  if (tone === 'success') return 'text-emerald-400';
  if (tone === 'error') return 'text-red-400';
  return 'text-blue-400';
}

export function isTerminalJobState(state: string) {
  return state === 'succeeded' ||
    state === 'failed' ||
    state === 'canceled' ||
    state === 'interrupted';
}

export function jobStateLabel(state: string) {
  const labels: Record<string, string> = {
    failed: '失败',
    canceled: '已取消',
    interrupted: '已中断',
  };
  return labels[state] || '未完成';
}

export function shortRevisionName(revision: DeploymentRevision) {
  return revision.source_commit
    ? revision.source_commit.slice(0, 7)
    : revision.id.slice(0, 8);
}

export function formatRevisionTime(value?: string | null) {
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

export function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : '请求失败，请稍后重试';
}
