import { type FormEvent, useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { type ApiError, type AuthProviders, api } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

type Mode = 'login' | 'register' | 'forgot' | 'mfa';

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
  const [mfaToken, setMfaToken] = useState('');
  const [mfaCode, setMfaCode] = useState('');
  const [providers, setProviders] = useState<AuthProviders | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api
      .authProviders()
      .then(setProviders)
      .catch(() => setProviders(null));
  }, []);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      if (mode === 'mfa') {
        await api.verifyMFA(mfaToken, mfaCode);
        await onAuthenticated();
      } else if (mode === 'forgot') {
        await api.forgotPassword(email);
        setForgotSent(true);
      } else if (mode === 'login') {
        const result = await api.login({ email, password });
        if (result.mfa_required && result.challenge_token) {
          setMfaToken(result.challenge_token);
          setMfaCode('');
          setMode('mfa');
        } else {
          await onAuthenticated();
        }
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
        {mode !== 'forgot' && mode !== 'mfa' ? (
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
            {mode === 'mfa' && (
              <label className="field">
                <span>{t('auth.mfaCode')}</span>
                <input
                  required
                  inputMode="numeric"
                  maxLength={6}
                  autoComplete="one-time-code"
                  value={mfaCode}
                  onChange={(event) => setMfaCode(event.target.value)}
                />
              </label>
            )}
            {mode === 'register' && <p className="hint">{t('auth.inviteHint')}</p>}
            {mode !== 'mfa' && (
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
            )}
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
            {(mode === 'login' || mode === 'register') && (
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
                  : mode === 'mfa'
                    ? t('auth.mfaSubmit')
                    : t('auth.forgotSubmit')}
            </button>
            {mode === 'login' && providers?.oidc_enabled && (
              <a
                className="btn btn-ghost btn-block"
                href={providers.oidc_login_url ?? '/api/v1/auth/oidc/login'}
              >
                {t('auth.ssoButton', { provider: providers.oidc_label ?? 'SSO' })}
              </a>
            )}
            {mode === 'login' && providers?.saml_enabled && (
              <a
                className="btn btn-ghost btn-block"
                href={providers.saml_login_url ?? '/api/v1/auth/saml/login'}
              >
                {t('auth.samlButton', { provider: providers.saml_label ?? 'SAML' })}
              </a>
            )}
            {mode === 'login' && (
              <button type="button" className="link-button" onClick={() => switchMode('forgot')}>
                {t('auth.forgotLink')}
              </button>
            )}
            {(mode === 'forgot' || mode === 'mfa') && (
              <button
                type="button"
                className="link-button"
                onClick={() => {
                  setMfaToken('');
                  setMfaCode('');
                  switchMode('login');
                }}
              >
                {t('auth.backToLogin')}
              </button>
            )}
          </form>
        )}
      </div>
    </div>
  );
}
