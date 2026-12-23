import { type FormEvent, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { type ApiError, api } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

type Mode = 'login' | 'register' | 'forgot';

export function AuthPage({ onAuthenticated }: { onAuthenticated: () => Promise<void> }) {
  const { t } = useI18n();
  const [searchParams] = useSearchParams();
  const inviteToken = searchParams.get('invite') ?? '';
  const invitedEmail = searchParams.get('email') ?? '';
  const [mode, setMode] = useState<Mode>(inviteToken ? 'register' : 'login');
  const [email, setEmail] = useState(invitedEmail);
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [forgotSent, setForgotSent] = useState(false);
  const [busy, setBusy] = useState(false);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      if (mode === 'forgot') {
        await api.forgotPassword(email);
        setForgotSent(true);
      } else if (mode === 'login') {
        await api.login({ email, password });
        await onAuthenticated();
      } else {
        await api.register({
          email,
          password,
          display_name: displayName,
          invite_token: inviteToken || undefined,
        });
        await onAuthenticated();
      }
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const switchMode = (next: Mode) => {
    setMode(next);
    setError(null);
    setForgotSent(false);
  };

  return (
    <div className="auth-screen">
      <div className="auth-card">
        <div className="auth-brand">
          <span className="brand-mark brand-mark-large" aria-hidden="true">
            A
          </span>
          <div>
            <h1>{mode === 'forgot' ? t('auth.resetTitle') : t('auth.welcome')}</h1>
            <p className="muted">{t('app.tagline')}</p>
          </div>
        </div>
        {mode !== 'forgot' ? (
          <div className="tabs" role="tablist" aria-label={t('auth.welcome')}>
            <button
              type="button"
              role="tab"
              aria-selected={mode === 'login'}
              className={mode === 'login' ? 'tab active' : 'tab'}
              onClick={() => switchMode('login')}
            >
              {t('auth.loginTab')}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={mode === 'register'}
              className={mode === 'register' ? 'tab active' : 'tab'}
              onClick={() => switchMode('register')}
            >
              {t('auth.registerTab')}
            </button>
          </div>
        ) : null}
        {forgotSent ? (
          <div className="stack">
            <p className="alert">{t('auth.forgotSent')}</p>
            <button
              type="button"
              className="btn btn-primary btn-block"
              onClick={() => switchMode('login')}
            >
              {t('auth.backToLogin')}
            </button>
          </div>
        ) : (
          <form className="form" onSubmit={submit}>
            <ErrorMessage error={error} />
            {mode === 'register' && inviteToken && <p className="hint">{t('auth.inviteHint')}</p>}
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
            {mode !== 'forgot' && (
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
            )}
            {mode === 'register' && <p className="hint">{t('auth.registerHint')}</p>}
            <button type="submit" className="btn btn-primary btn-block" disabled={busy}>
              {mode === 'login'
                ? t('auth.loginSubmit')
                : mode === 'register'
                  ? t('auth.registerSubmit')
                  : t('auth.forgotSubmit')}
            </button>
            {mode === 'login' && (
              <button type="button" className="link-button" onClick={() => switchMode('forgot')}>
                {t('auth.forgotLink')}
              </button>
            )}
            {mode === 'forgot' && (
              <button type="button" className="link-button" onClick={() => switchMode('login')}>
                {t('auth.backToLogin')}
              </button>
            )}
          </form>
        )}
      </div>
    </div>
  );
}
