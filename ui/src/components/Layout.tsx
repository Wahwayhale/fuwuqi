import { type ReactNode } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useAuth } from '../api/auth';
import { TaskCenter } from './TaskCenter';

export function Layout({ children }: { children: ReactNode }) {
  const { username, logout } = useAuth();
  const navigate = useNavigate();

  return (
    <div className="flex h-screen bg-slate-950 text-slate-100">
      <aside className="w-56 bg-slate-900 border-r border-slate-800 flex flex-col">
        <div className="p-4 border-b border-slate-800">
          <h1 className="text-lg font-bold text-white">HomeServ</h1>
          <p className="text-xs text-slate-500">私有云服务器</p>
        </div>
        <nav className="flex-1 p-2 space-y-1">
          <NavItem to="/" icon="📊">总览</NavItem>
          <NavItem to="/deploy" icon="🚀">部署服务</NavItem>
          <NavItem to="/databases" icon="🗄️">数据库</NavItem>
          <NavItem to="/alerts" icon="🔔">告警</NavItem>
          <NavItem to="/environment" icon="🔍">环境检测</NavItem>
          <NavItem to="/settings" icon="⚙️">设置</NavItem>
        </nav>
        <TaskCenter />
        <div className="p-3 border-t border-slate-800">
          <div className="flex items-center justify-between">
            <span className="text-xs text-slate-500">{username}</span>
            <button
              onClick={() => { logout(); navigate('/login'); }}
              className="text-xs text-slate-500 hover:text-slate-300"
            >
              退出
            </button>
          </div>
        </div>
      </aside>
      <main className="flex-1 overflow-auto">
        {children}
      </main>
    </div>
  );
}

function NavItem({ to, icon, children }: { to: string; icon: string; children: ReactNode }) {
  const { pathname } = useLocation();
  const isActive = to === '/' ? pathname === '/' : pathname.startsWith(to);
  return (
    <Link
      to={to}
      className={`flex items-center gap-2 px-3 py-2 rounded-md text-sm transition-colors ${
        isActive
          ? 'bg-blue-600/20 text-blue-400'
          : 'text-slate-400 hover:bg-slate-800 hover:text-slate-200'
      }`}
    >
      <span>{icon}</span>
      <span>{children}</span>
    </Link>
  );
}
