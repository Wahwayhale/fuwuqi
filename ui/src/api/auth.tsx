import { createContext, useContext, useState, useEffect, type ReactNode } from 'react';
import { api } from '../api/client';

interface AuthContextType {
  initialized: boolean | null;
  initializationError: string | null;
  token: string | null;
  username: string | null;
  login: (username: string, password: string) => Promise<void>;
  setup: (username: string, password: string) => Promise<void>;
  logout: () => void;
}

const AuthContext = createContext<AuthContextType>(null!);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [initialized, setInitialized] = useState<boolean | null>(null);
  const [initializationError, setInitializationError] = useState<string | null>(null);
  const [token, setToken] = useState<string | null>(localStorage.getItem('homeserv_token'));
  const [username, setUsername] = useState<string | null>(localStorage.getItem('homeserv_username'));

  useEffect(() => {
    api.auth.status().then((data) => {
      setInitialized(data.initialized);
      setInitializationError(null);
    }).catch((error: unknown) => {
      setInitializationError(error instanceof Error ? error.message : '无法连接 HomeServ 服务');
    });
  }, []);

  useEffect(() => {
    const handleUnauthorized = () => {
      localStorage.removeItem('homeserv_token');
      localStorage.removeItem('homeserv_username');
      setToken(null);
      setUsername(null);
    };
    window.addEventListener('homeserv:unauthorized', handleUnauthorized);
    return () => window.removeEventListener('homeserv:unauthorized', handleUnauthorized);
  }, []);

  const login = async (user: string, password: string) => {
    const result = await api.auth.login(user, password);
    localStorage.setItem('homeserv_token', result.token);
    localStorage.setItem('homeserv_username', result.username);
    setToken(result.token);
    setUsername(result.username);
  };

  const setup = async (user: string, password: string) => {
    const result = await api.auth.setup(user, password);
    localStorage.setItem('homeserv_token', result.token);
    localStorage.setItem('homeserv_username', result.username);
    setToken(result.token);
    setUsername(result.username);
    setInitialized(true);
  };

  const logout = () => {
    localStorage.removeItem('homeserv_token');
    localStorage.removeItem('homeserv_username');
    setToken(null);
    setUsername(null);
  };

  return (
    <AuthContext.Provider value={{ initialized, initializationError, token, username, login, setup, logout }}>
      {children}
    </AuthContext.Provider>
  );
}

// oxlint-disable-next-line react/only-export-components
export function useAuth() {
  return useContext(AuthContext);
}
