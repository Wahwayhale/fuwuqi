import { createContext, useContext, useState, useEffect, type ReactNode } from 'react';
import { api } from '../api/client';

interface AuthContextType {
  initialized: boolean | null;
  token: string | null;
  username: string | null;
  login: (username: string, password: string) => Promise<void>;
  setup: (username: string, password: string) => Promise<void>;
  logout: () => void;
}

const AuthContext = createContext<AuthContextType>(null!);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [initialized, setInitialized] = useState<boolean | null>(null);
  const [token, setToken] = useState<string | null>(localStorage.getItem('homeserv_token'));
  const [username, setUsername] = useState<string | null>(localStorage.getItem('homeserv_username'));

  useEffect(() => {
    api.auth.status().then((data) => {
      setInitialized(data.initialized);
    }).catch(() => {
      setInitialized(false);
    });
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
    <AuthContext.Provider value={{ initialized, token, username, login, setup, logout }}>
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth() {
  return useContext(AuthContext);
}