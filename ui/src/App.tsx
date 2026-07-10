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

function AppRoutes() {
  const { initialized, token } = useAuth();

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
