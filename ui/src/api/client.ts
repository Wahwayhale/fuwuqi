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

  const res = await fetch(`${API_BASE}${path}`, {
    ...options,
    headers,
  });

  const data = await res.json();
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
  cpu_limit?: number;
  auto_restart?: boolean;
  restart_count?: number;
  container_id?: string;
  created_at: string;
}

export interface EnvVar {
  id: string;
  service_id: string;
  key: string;
  value: string;
  is_secret: boolean;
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
    create: (data: Partial<Service> & { project_source: string }) =>
      request<{ id: string }>('/api/v1/services', {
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
    update: (id: string, data: Partial<Service>) =>
      request<{ updated: boolean; need_restart: boolean }>(`/api/v1/services/${id}`, {
        method: 'PUT',
        body: JSON.stringify(data),
      }),
    logs: (id: string) =>
      request<{ logs: string }>(`/api/v1/services/${id}/logs`),
    stats: (id: string) =>
      request<{ cpu: number; memory: number }>(`/api/v1/services/${id}/stats`),
    env: {
      list: (serviceId: string) =>
        request<EnvVar[]>(`/api/v1/services/${serviceId}/env`),
      create: (serviceId: string, data: { key: string; value: string; is_secret: boolean }) =>
        request<EnvVar>(`/api/v1/services/${serviceId}/env`, {
          method: 'POST',
          body: JSON.stringify(data),
        }),
      update: (serviceId: string, varId: string, data: { key?: string; value?: string; is_secret?: boolean }) =>
        request<{ updated: boolean }>(`/api/v1/services/${serviceId}/env/${varId}`, {
          method: 'PUT',
          body: JSON.stringify(data),
        }),
      delete: (serviceId: string, varId: string) =>
        request<void>(`/api/v1/services/${serviceId}/env/${varId}`, { method: 'DELETE' }),
    },
  },
  projects: {
    upload: async (file: File) => {
      const token = localStorage.getItem('homeserv_token');
      const formData = new FormData();
      formData.append('file', file);
      const res = await fetch('/api/v1/projects/upload', {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}` },
        body: formData,
      });
      const data = await res.json();
      if (data.code !== 0) throw new Error(data.message);
      return data.data as ScanResult;
    },
    gitImport: (url: string, branch: string) =>
      request<ScanResult>('/api/v1/projects/git', {
        method: 'POST',
        body: JSON.stringify({ url, branch }),
      }),
    scan: (path: string) =>
      request<ScanResult>('/api/v1/projects/scan', {
        method: 'POST',
        body: JSON.stringify({ path }),
      }),
  },
  databases: {
    list: () => request<any[]>('/api/v1/databases'),
    create: (data: { name: string; db_type: string; db_version: string; password: string; disk_limit_gb: number }) =>
      request<any>('/api/v1/databases', {
        method: 'POST',
        body: JSON.stringify(data),
      }),
    delete: (id: string) =>
      request<void>(`/api/v1/databases/${id}`, { method: 'DELETE' }),
  },
  network: {
    status: () =>
      request<NetworkStatus>('/api/v1/network/status'),
    startTunnel: () =>
      request<TunnelStatus>('/api/v1/network/tunnel/start', { method: 'POST' }),
    stopTunnel: () =>
      request<void>('/api/v1/network/tunnel/stop', { method: 'POST' }),
    openFirewall: () =>
      request<{ opened: boolean }>('/api/v1/network/firewall/open', { method: 'POST' }),
  },

  system: {
    info: () => request<{ version: string; uptime: number }>('/api/v1/system/info'),
    resources: () => request<HostResources>('/api/v1/system/resources'),
    alerts: () => request<any[]>('/api/v1/system/alerts'),
    runtimeStatus: () => request<RuntimeStatus>('/api/v1/system/runtime/status'),
    runtimeInstall: () =>
      request<{ status: string }>('/api/v1/system/runtime/install', { method: 'POST' }),
  },

};