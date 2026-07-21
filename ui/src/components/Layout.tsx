import { useEffect, useState, type ReactNode } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { useAuth } from '../api/auth';
import { TaskCenter } from './TaskCenter';

export function Layout({ children }: { children: ReactNode }) {
  const { username, logout } = useAuth();
  const { pathname } = useLocation();
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  useEffect(() => {
    setMobileNavOpen(false);
  }, [pathname]);

  return (
    <div className="flex h-screen bg-slate-950 text-slate-100">
      <header className="fixed inset-x-0 top-0 z-30 flex h-14 items-center justify-between border-b border-slate-800 bg-slate-900 px-4 md:hidden">
        <div>
          <p className="text-base font-bold text-white">HomeServ</p>
          <p className="text-xs text-slate-500">私有云服务器</p>
        </div>
        <button
          type="button"
          aria-label={mobileNavOpen ? '关闭导航' : '打开导航'}
          aria-expanded={mobileNavOpen}
          aria-controls="primary-navigation"
          onClick={() => setMobileNavOpen(open => !open)}
          className="flex h-9 w-9 items-center justify-center rounded-md border border-slate-700 bg-slate-800 text-xl text-slate-200"
        >
          {mobileNavOpen ? '×' : '☰'}
        </button>
      </header>

      {mobileNavOpen && (
        <button
          type="button"
          aria-label="关闭导航"
          onClick={() => setMobileNavOpen(false)}
          className="fixed inset-0 z-30 bg-black/60 md:hidden"
        />
      )}

      <aside
        id="primary-navigation"
        className={`fixed inset-y-0 left-0 z-40 flex w-64 flex-col border-r border-slate-800 bg-slate-900 transition-transform duration-200 md:static md:z-auto md:w-56 md:shrink-0 md:translate-x-0 ${
          mobileNavOpen ? 'translate-x-0' : '-translate-x-full'
        }`}
      >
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
              onClick={logout}
              className="text-xs text-slate-500 hover:text-slate-300"
            >
              退出
            </button>
          </div>
        </div>
      </aside>
      <main className="min-w-0 flex-1 overflow-auto pt-14 md:pt-0">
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
