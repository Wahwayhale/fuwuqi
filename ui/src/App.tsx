import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom';
import { SWRConfig } from 'swr';
import { AuthProvider, useAuth } from './api/auth';
import { Layout } from './components/Layout';
import { SetupPage, LoginPage } from './pages/Setup';
import { DashboardPage } from './pages/Dashboard';
import { DeployPage } from './pages/Deploy';
import { ServiceDetailPage } from './pages/ServiceDetail';
import { DatabasesPage } from './pages/Databases';
import { SettingsPage } from './pages/Settings';
import { AlertsPage } from './pages/Alerts';
import { EnvironmentCheckPage } from './pages/EnvironmentCheck';

function AppRoutes() {
  const { initialized, initializationError, token } = useAuth();

  if (initializationError) {
    return (
      <div className="flex items-center justify-center h-screen bg-slate-950 text-slate-200">
        <div className="w-full max-w-md border border-red-500/30 bg-slate-900 p-6 text-center">
          <h1 className="text-lg font-semibold text-white">无法连接 HomeServ</h1>
          <p className="mt-2 text-sm text-slate-400">{initializationError}</p>
          <button
            onClick={() => window.location.reload()}
            className="mt-4 px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white text-sm"
          >
            重试
          </button>
        </div>
      </div>
    );
  }

  if (initialized === null) {
    return <div className="flex items-center justify-center h-screen bg-slate-950 text-slate-500">加载中...</div>;
  }

  if (!initialized) {
    return <SetupPage />;
  }

  if (!token) {
    return <LoginPage />;
  }

  return (
    <Layout>
      <Routes>
        <Route path="/" element={<DashboardPage />} />
        <Route path="/deploy" element={<DeployPage />} />
        <Route path="/service/:id" element={<ServiceDetailPage />} />
        <Route path="/databases" element={<DatabasesPage />} />
        <Route path="/alerts" element={<AlertsPage />} />
        <Route path="/environment" element={<EnvironmentCheckPage />} />
        <Route path="/settings" element={<SettingsPage />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Layout>
  );
}

export default function App() {
  return (
    <SWRConfig value={{ revalidateOnFocus: false }}>
      <BrowserRouter>
        <AuthProvider>
          <AppRoutes />
        </AuthProvider>
      </BrowserRouter>
    </SWRConfig>
  );
}
