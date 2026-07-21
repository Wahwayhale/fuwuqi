const API_BASE = '';

async function request<T>(path: string, options?: RequestInit): Promise<T> {
  const token = localStorage.getItem('homeserv_token');
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...(options?.headers as Record<string, string>),
  };
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }

  let res: Response;
  try {
    res = await fetch(`${API_BASE}${path}`, {
      ...options,
      headers,
    });
  } catch (e: any) {
    throw new Error('网络请求失败：' + (e.message || '请检查服务是否正常运行'));
  }

  if (res.status === 401) {
    window.dispatchEvent(new Event('homeserv:unauthorized'));
  }

  // Handle non-JSON responses gracefully
  const contentType = res.headers.get('content-type') || '';
  if (!contentType.includes('application/json')) {
    if (res.ok) {
      return undefined as T;
    }
    throw new Error(`请求失败 (${res.status})`);
  }

  let data: any;
  try {
    data = await res.json();
  } catch {
    throw new Error('解析响应失败');
  }

  if (data.code !== 0) {
    throw new Error(data.message || 'Request failed');
  }
  return data.data as T;
}

export interface AuthStatus {
  initialized: boolean;
}

export interface LoginResult {
  token: string;
  username: string;
}

export interface Service {
  id: string;
  name: string;
  project_type: string;
  runtime_version: string;
  status: string;
  port: number;
  memory_limit_mb: number;
  disk_limit_gb: number;
  disk_used_mb?: number;
  disk_quota_status?: 'ok' | 'warning' | 'exceeded' | 'unknown';
  disk_checked_at?: string;
  cpu_limit?: number;
  auto_restart?: boolean;
  restart_count?: number;
  health_check_type: 'tcp' | 'http';
  health_check_path: string;
  health_check_expected_status: number;
  health_check_timeout_seconds: number;
  health_check_interval_seconds: number;
  health_check_failure_threshold: number;
  container_id?: string;
  created_at: string;
  webhook_secret_set?: boolean;
  webhook_url?: string;
}

export interface EnvVar {
  id: string;
  service_id: string;
  key: string;
  value: string;
  is_secret: boolean;
}

export interface ServiceLogItem {
  id: number;
  container_id: string;
  message: string;
  logged_at: string;
}

export interface ServiceLogPage {
  items: ServiceLogItem[];
  has_more: boolean;
  next_before_id: number;
}

export interface RuntimeStatus {
  wsl2_installed: boolean;
  containerd_ready: boolean;
  traefik_ready: boolean;
}

export interface HostResources {
  cpu_percent: number;
  memory_total_mb: number;
  memory_used_mb: number;
  memory_percent: number;
  disk_total_gb: number;
  disk_used_gb: number;
  disk_percent: number;
}

export interface ScanResult {
  project_dir: string;
  type: string;
  version: string;
  port: number;
  confidence: number;
}

export interface NetworkStatus {
  has_ipv6_public: boolean;
  ipv6_address: string;
  cloudflare_ready: boolean;
  tunnel_active: boolean;
  tunnel_type: string;
  tunnel_domain: string;
  firewall_open: boolean;
}

export interface TunnelStatus {
  type: string;
  active: boolean;
  domain: string;
}

export interface DatabaseInfo {
  id: string;
  name: string;
  db_type: string;
  db_version: string;
  internal_host: string;
  internal_port: number;
  disk_limit_gb: number;
  disk_used_mb?: number;
  disk_quota_status?: 'ok' | 'warning' | 'exceeded' | 'unknown';
  disk_checked_at?: string;
  status: string;
  backup_enabled?: boolean;
  backup_cron?: string;
  backup_retention?: number;
  created_at?: string;
}

export interface BackupInfo {
  id: string;
  database_id: string;
  file_path: string;
  file_size_mb: number;
  status: string;
  checksum_sha256: string;
  verification_status: 'pending' | 'verified' | 'failed';
  verified_at?: string;
  verification_error?: string;
  drill_status: 'not_run' | 'running' | 'passed' | 'failed';
  drill_checked_at?: string;
  drill_error?: string;
  created_at: string;
}

export interface AlertInfo {
  id: string;
  service_id: string;
  level: string;
  message: string;
  resolved: boolean;
  created_at: string;
}

export interface UpdateInfo {
  has_update: boolean;
  current_version: string;
  latest_version: string;
  download_url: string;
  release_note: string;
  published_at: string;
}

export interface UpdateStatus {
  state: 'idle' | 'checking' | 'downloading' | 'verifying' | 'restarting' | 'failed';
  message: string;
  error?: string;
  latest_version?: string;
  downloaded_bytes?: number;
  total_bytes?: number;
  in_progress: boolean;
  updated_at: string;
}

export type JobState = 'queued' | 'running' | 'succeeded' | 'failed' | 'canceled' | 'interrupted';

export interface JobInfo {
  id: string;
  type: string;
  target_id: string;
  state: JobState;
  stage: string;
  progress: number;
  message: string;
  error: string;
  cancel_requested: boolean;
  cancelable: boolean;
  created_at: string;
  started_at?: string;
  finished_at?: string;
  updated_at: string;
}

export interface JobListResult {
  items: JobInfo[];
  active_count: number;
}

export const JOBS_KEY = '/api/v1/jobs?limit=20';

export interface DeploymentRevision {
  id: string;
  service_id: string;
  job_id: string;
  image_tag: string;
  source_commit: string;
  state: string;
  health_message: string;
  created_at: string;
  activated_at?: string | null;
}

export const serviceRevisionsKey = (serviceId: string, limit = 20) =>
  `/api/v1/services/${encodeURIComponent(serviceId)}/revisions?limit=${limit}`;

export interface SystemInfo {
  version: string;
  uptime: number;
  start_time: string;
}

export interface EndpointInfo {
  id: string;
  service_id: string;
  domain: string;
  domain_type: string;
  tunnel_type: string;
  ssl_status: string;
  ssl_expires_at?: string;
}

export interface ComponentStatus {
  name: string;
  label: string;
  required: boolean;
  installed: boolean;
  version?: string;
  can_auto_install: boolean;
  detail?: string;
}

export interface ComponentsCheckResult {
  components: ComponentStatus[];
  all_ready: boolean;
}

export interface InstallProgressEntry {
  time: string;
  step: string;
  message: string;
  level: string;
}

export const api = {
  auth: {
    status: () => request<AuthStatus>('/api/v1/auth/status'),
    setup: (username: string, password: string) =>
      request<LoginResult>('/api/v1/auth/setup', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      }),
    login: (username: string, password: string) =>
      request<LoginResult>('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      }),
  },
  services: {
    list: () => request<Service[]>('/api/v1/services'),
    get: (id: string) => request<Service>(`/api/v1/services/${id}`),
    create: (data: Partial<Service> & { project_source: string; project_path?: string; git_url?: string; git_branch?: string }) =>
      request<{ id: string; job_id: string; status: string }>('/api/v1/services', {
        method: 'POST',
        body: JSON.stringify(data),
      }),
    delete: (id: string) =>
      request<void>(`/api/v1/services/${id}`, { method: 'DELETE' }),
    start: (id: string) =>
      request<void>(`/api/v1/services/${id}/start`, { method: 'POST' }),
    stop: (id: string) =>
      request<void>(`/api/v1/services/${id}/stop`, { method: 'POST' }),
    restart: (id: string) =>
      request<void>(`/api/v1/services/${id}/restart`, { method: 'POST' }),
    redeploy: (id: string) =>
      request<{ job_id: string; status: JobState }>(`/api/v1/services/${id}/redeploy`, { method: 'POST' }),
    update: (id: string, data: Partial<Service>) =>
      request<{ updated: boolean; need_restart: boolean; resources_applied: boolean }>(`/api/v1/services/${id}`, {
        method: 'PUT',
        body: JSON.stringify(data),
      }),
    stats: (id: string) =>
      request<{ cpu: number; memory: number }>(`/api/v1/services/${id}/stats`),
    logHistory: (id: string, options?: { query?: string; limit?: number; beforeId?: number }) => {
      const params = new URLSearchParams();
      if (options?.query) params.set('q', options.query);
      if (options?.limit) params.set('limit', String(options.limit));
      if (options?.beforeId) params.set('before_id', String(options.beforeId));
      const suffix = params.size > 0 ? `?${params.toString()}` : '';
      return request<ServiceLogPage>(`/api/v1/services/${id}/logs/history${suffix}`);
    },
    env: {
      list: (serviceId: string) =>
        request<EnvVar[]>(`/api/v1/services/${serviceId}/env`),
      create: (serviceId: string, data: { key: string; value: string; is_secret: boolean }) =>
        request<EnvVar & { needs_redeploy: boolean }>(`/api/v1/services/${serviceId}/env`, {
          method: 'POST',
          body: JSON.stringify(data),
        }),
      update: (serviceId: string, varId: string, data: { key?: string; value?: string; is_secret?: boolean }) =>
        request<{ updated: boolean; needs_redeploy: boolean }>(`/api/v1/services/${serviceId}/env/${varId}`, {
          method: 'PUT',
          body: JSON.stringify(data),
        }),
      delete: (serviceId: string, varId: string) =>
        request<{ deleted: boolean; needs_redeploy: boolean }>(`/api/v1/services/${serviceId}/env/${varId}`, { method: 'DELETE' }),
    },
  },
  projects: {
    upload: async (file: File) => {
      const token = localStorage.getItem('homeserv_token');
      const formData = new FormData();
      formData.append('file', file);
      let res: Response;
      try {
        res = await fetch('/api/v1/projects/upload', {
          method: 'POST',
          headers: { Authorization: `Bearer ${token}` },
          body: formData,
        });
      } catch (e: any) {
        throw new Error('上传失败：' + (e.message || '网络错误'));
      }
      const data = await res.json();
      if (data.code !== 0) throw new Error(data.message);
      return data.data as ScanResult;
    },
    gitImport: (url: string, branch: string) =>
      request<ScanResult>('/api/v1/projects/git', {
        method: 'POST',
        body: JSON.stringify({ url, branch }),
      }),
  },
  databases: {
    list: () => request<DatabaseInfo[]>('/api/v1/databases'),
    create: (data: { name: string; db_type: string; db_version: string; password: string; disk_limit_gb: number }) =>
      request<any>('/api/v1/databases', {
        method: 'POST',
        body: JSON.stringify(data),
      }),
    delete: (id: string) =>
      request<void>(`/api/v1/databases/${id}`, { method: 'DELETE' }),
    backup: (id: string) =>
      request<{ status: string }>(`/api/v1/databases/${id}/backup`, { method: 'POST' }),
    restore: (id: string, backupId: string) =>
      request<{ status: string }>(`/api/v1/databases/${id}/restore`, {
        method: 'POST',
        body: JSON.stringify({ backup_id: backupId }),
      }),
    backups: (id: string) =>
      request<BackupInfo[]>(`/api/v1/databases/${id}/backups`),
    deleteBackup: (dbId: string, backupId: string) =>
      request<void>(`/api/v1/databases/${dbId}/backups/${backupId}`, { method: 'DELETE' }),
    verifyBackup: (dbId: string, backupId: string) =>
      request<{ verification_status: string }>(`/api/v1/databases/${dbId}/backups/${backupId}/verify`, { method: 'POST' }),
    drillBackup: (dbId: string, backupId: string) =>
      request<{ drill_status: string }>(`/api/v1/databases/${dbId}/backups/${backupId}/drill`, { method: 'POST' }),
    updateBackupConfig: (id: string, data: { backup_enabled?: boolean; backup_cron?: string; backup_retention?: number }) =>
      request<{ updated: boolean }>(`/api/v1/databases/${id}/backup-config`, {
        method: 'PUT',
        body: JSON.stringify(data),
      }),
  },
  network: {
    status: () =>
      request<NetworkStatus>('/api/v1/network/status'),
    startTunnel: () =>
      request<TunnelStatus>('/api/v1/network/tunnel/start', { method: 'POST' }),
    stopTunnel: () =>
      request<void>(`/api/v1/network/tunnel/stop`, { method: 'POST' }),
    openFirewall: () =>
      request<{ opened: boolean }>('/api/v1/network/firewall/open', { method: 'POST' }),
    frpStatus: () =>
      request<{ active: boolean; installed: boolean }>('/api/v1/network/frp/status'),
    frpStart: (data: { server_addr: string; server_port: number; token: string; local_port: number; remote_port: number }) =>
      request<{ status: string }>('/api/v1/network/frp/start', {
        method: 'POST',
        body: JSON.stringify(data),
      }),
    frpStop: () =>
      request<{ stopped: boolean }>('/api/v1/network/frp/stop', { method: 'POST' }),
  },

  system: {
    info: () => request<SystemInfo>('/api/v1/system/info'),
    resources: () => request<HostResources>('/api/v1/system/resources'),
    alerts: () => request<AlertInfo[]>('/api/v1/system/alerts'),
    resolveAlert: (id: string) =>
      request<{ resolved: boolean }>(`/api/v1/system/alerts/${id}/resolve`, { method: 'POST' }),
    runtimeStatus: () => request<RuntimeStatus>('/api/v1/system/runtime/status'),
    checkComponents: () =>
      request<ComponentsCheckResult>('/api/v1/system/components/check'),
    installComponents: () =>
      request<{ status: string }>('/api/v1/system/runtime/install', { method: 'POST' }),
    getAutostart: () =>
      request<{ enabled: boolean }>('/api/v1/system/autostart'),
    setAutostart: (enabled: boolean) =>
      request<{ enabled: boolean }>('/api/v1/system/autostart', {
        method: 'POST',
        body: JSON.stringify({ enabled }),
      }),
    checkUpdate: () =>
      request<UpdateInfo>('/api/v1/system/update/check'),
    updateStatus: () =>
      request<UpdateStatus>('/api/v1/system/update/status'),
    applyUpdate: () =>
      request<UpdateStatus>('/api/v1/system/update/apply', { method: 'POST' }),
    exportData: () =>
      request<any>('/api/v1/system/export'),
    importData: (data: any) =>
      request<{ services: number; databases: number; env_vars: number; endpoints: number }>('/api/v1/system/import', {
        method: 'POST',
        body: JSON.stringify(data),
      }),
  },

  jobs: {
    list: (
      limit = 20,
      filters?: { type?: string; targetId?: string; active?: boolean }
    ) => {
      const params = new URLSearchParams({ limit: String(limit) });
      if (filters?.type) params.set('type', filters.type);
      if (filters?.targetId) params.set('target_id', filters.targetId);
      if (filters?.active !== undefined) params.set('active', String(filters.active));
      return request<JobListResult>(`/api/v1/jobs?${params.toString()}`);
    },
    get: (id: string) =>
      request<JobInfo>(`/api/v1/jobs/${id}`),
    cancel: (id: string) =>
      request<JobInfo>(`/api/v1/jobs/${id}/cancel`, { method: 'POST' }),
  },

  revisions: {
    list: (serviceId: string, limit = 20) =>
      request<DeploymentRevision[]>(serviceRevisionsKey(serviceId, limit)),
    rollback: (serviceId: string, revisionId: string) =>
      request<{ job_id: string; status?: string }>(
        `/api/v1/services/${encodeURIComponent(serviceId)}/revisions/${encodeURIComponent(revisionId)}/rollback`,
        { method: 'POST' },
      ),
  },

  endpoints: {
    list: () => request<EndpointInfo[]>('/api/v1/endpoints'),
    sync: () => request<{ synced: boolean }>('/api/v1/endpoints/sync', { method: 'POST' }),
    create: (serviceId: string, domain: string) =>
      request<{ id: string; domain: string; ssl_status: string }>(`/api/v1/services/${serviceId}/endpoints`, {
        method: 'POST',
        body: JSON.stringify({ domain }),
      }),
    delete: (id: string) =>
      request<void>(`/api/v1/endpoints/${id}`, { method: 'DELETE' }),
  },

  webhook: {
    update: (serviceId: string, secret: string) =>
      request<{ updated: boolean }>(`/api/v1/services/${serviceId}/webhook`, {
        method: 'PUT',
        body: JSON.stringify({ webhook_secret: secret }),
      }),
  },
};
