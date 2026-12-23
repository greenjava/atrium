import { type FormEvent, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { type ApiError, api } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function ResetPasswordPage() {
  const { t } = useI18n();
  const [searchParams] = useSearchParams();
  const token = searchParams.get('token') ?? '';
  const [password, setPassword] = useState('');
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [done, setDone] = useState(false);
  const [busy, setBusy] = useState(false);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.resetPassword(token, password);
      setDone(true);
      setPassword('');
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
            <h1>{t('auth.resetTitle')}</h1>
            <p className="muted">{t('app.tagline')}</p>
          </div>
        </div>
        {done ? (
          <div className="stack">
            <p className="alert">{t('auth.resetSuccess')}</p>
            <Link to="/" className="btn btn-primary btn-block">
              {t('auth.backToLogin')}
            </Link>
          </div>
        ) : (
          <form className="form" onSubmit={submit}>
            <ErrorMessage error={error} />
            {!token && <p className="alert alert-error">{t('auth.missingToken')}</p>}
            <label className="field">
              <span>{t('auth.newPassword')}</span>
              <input
                required
                type="password"
                autoComplete="new-password"
                minLength={8}
                maxLength={72}
                value={password}
                onChange={(event) => setPassword(event.target.value)}
              />
            </label>
            <button type="submit" className="btn btn-primary btn-block" disabled={busy || !token}>
              {t('auth.resetSubmit')}
            </button>
            <Link to="/" className="link-button">
              {t('auth.backToLogin')}
            </Link>
          </form>
        )}
      </div>
    </div>
  );
}
