import { type FormEvent, useState } from 'react';
import { type ApiError, api } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

type Mode = 'login' | 'register';

export function AuthPage({ onAuthenticated }: { onAuthenticated: () => Promise<void> }) {
  const { t } = useI18n();
  const [mode, setMode] = useState<Mode>('login');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      if (mode === 'login') {
        await api.login({ email, password });
      } else {
        await api.register({ email, password, display_name: displayName });
      }
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-screen">
      <div className="auth-card">
        <div className="auth-brand">
          <span className="brand-mark brand-mark-large" aria-hidden="true">
            A
          </span>
          <div>
            <h1>{t('auth.welcome')}</h1>
            <p className="muted">{t('app.tagline')}</p>
          </div>
        </div>
        <div className="tabs" role="tablist" aria-label={t('auth.welcome')}>
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'login'}
            className={mode === 'login' ? 'tab active' : 'tab'}
            onClick={() => setMode('login')}
          >
            {t('auth.loginTab')}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'register'}
            className={mode === 'register' ? 'tab active' : 'tab'}
            onClick={() => setMode('register')}
          >
            {t('auth.registerTab')}
          </button>
        </div>
        <form className="form" onSubmit={submit}>
          <ErrorMessage error={error} />
          {mode === 'register' && (
            <label className="field">
              <span>{t('auth.displayName')}</span>
              <input
                required
                autoComplete="name"
                maxLength={100}
                value={displayName}
                onChange={(event) => setDisplayName(event.target.value)}
              />
            </label>
          )}
          <label className="field">
            <span>{t('auth.email')}</span>
            <input
              required
              type="email"
              autoComplete="email"
              value={email}
              onChange={(event) => setEmail(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('auth.password')}</span>
            <input
              required
              type="password"
              autoComplete={mode === 'login' ? 'current-password' : 'new-password'}
              minLength={8}
              maxLength={72}
              value={password}
              onChange={(event) => setPassword(event.target.value)}
            />
          </label>
          {mode === 'register' && <p className="hint">{t('auth.registerHint')}</p>}
          <button type="submit" className="btn btn-primary btn-block" disabled={busy}>
            {mode === 'login' ? t('auth.loginSubmit') : t('auth.registerSubmit')}
          </button>
        </form>
      </div>
    </div>
  );
}
