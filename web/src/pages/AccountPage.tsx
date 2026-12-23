import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { type ApiError, api, type MFASetup } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function AccountPage() {
  const { t } = useI18n();
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [setup, setSetup] = useState<MFASetup | null>(null);
  const [code, setCode] = useState('');
  const [password, setPassword] = useState('');
  const [disableCode, setDisableCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    try {
      const status = await api.mfaStatus();
      setEnabled(status.enabled);
      if (status.enabled) setSetup(null);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  const startSetup = async () => {
    setBusy(true);
    setError(null);
    try {
      setSetup(await api.setupMFA());
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const enable = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.enableMFA(code);
      setCode('');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const disable = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.disableMFA(password, disableCode);
      setPassword('');
      setDisableCode('');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="stack-lg">
      <Link to="/" className="back-link">
        ← {t('nav.courses')}
      </Link>
      <div className="page-header">
        <h1>{t('account.title')}</h1>
      </div>
      <ErrorMessage error={error} />

      <section className="card stack">
        <h2>{t('account.mfa')}</h2>
        {enabled === null && <p className="muted">{t('common.loading')}</p>}
        {enabled === false && (
          <>
            <p className="muted">{t('account.mfaDisabled')}</p>
            {!setup && (
              <div className="form-actions">
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={busy}
                  onClick={() => void startSetup()}
                >
                  {t('account.setupMfa')}
                </button>
              </div>
            )}
            {setup && (
              <form className="form" onSubmit={enable}>
                <p className="hint">{t('account.mfaSetupHint')}</p>
                <p>
                  <strong>{t('account.secret')}:</strong> <code>{setup.secret}</code>
                </p>
                <p className="metadata">
                  <code>{setup.otpauth_url}</code>
                </p>
                <label className="field">
                  <span>{t('account.code')}</span>
                  <input
                    required
                    inputMode="numeric"
                    maxLength={6}
                    value={code}
                    onChange={(event) => setCode(event.target.value)}
                  />
                </label>
                <div className="form-actions">
                  <button type="submit" className="btn btn-primary" disabled={busy}>
                    {t('account.enableMfa')}
                  </button>
                </div>
              </form>
            )}
          </>
        )}
        {enabled === true && (
          <>
            <p>
              <span className="badge badge-accent">{t('account.mfaEnabled')}</span>
            </p>
            <form className="form" onSubmit={disable}>
              <label className="field">
                <span>{t('auth.password')}</span>
                <input
                  required
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                />
              </label>
              <label className="field">
                <span>{t('account.code')}</span>
                <input
                  required
                  inputMode="numeric"
                  maxLength={6}
                  value={disableCode}
                  onChange={(event) => setDisableCode(event.target.value)}
                />
              </label>
              <div className="form-actions">
                <button type="submit" className="btn btn-danger" disabled={busy}>
                  {t('account.disableMfa')}
                </button>
              </div>
            </form>
          </>
        )}
      </section>
    </div>
  );
}
