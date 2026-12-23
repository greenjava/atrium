import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { type ApiError, type AppNotification, api } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function NotificationsPage() {
  const { t, lang } = useI18n();
  const [items, setItems] = useState<AppNotification[] | null>(null);
  const [unread, setUnread] = useState(0);
  const [emailEnabled, setEmailEnabled] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    try {
      const [list, prefs] = await Promise.all([
        api.listNotifications(100),
        api.notificationPreferences(),
      ]);
      setItems(list.notifications);
      setUnread(list.unread);
      setEmailEnabled(prefs.email_enabled);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  const run = async (action: () => Promise<unknown>) => {
    setBusy(true);
    setError(null);
    try {
      await action();
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const formatDate = (iso: string) => {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'short' }).format(date);
  };

  if (items === null && !error) return <p className="muted">{t('common.loading')}</p>;

  return (
    <div className="stack-lg">
      <Link to="/" className="back-link">
        ← {t('nav.courses')}
      </Link>
      <div className="page-header">
        <div>
          <h1>{t('notifications.title')}</h1>
          <p className="muted">{t('notifications.unreadCount', { count: unread })}</p>
        </div>
        <div className="form-actions">
          <button
            type="button"
            className="btn btn-ghost"
            disabled={busy || unread === 0}
            onClick={() => void run(() => api.markAllNotificationsRead())}
          >
            {t('notifications.markAllRead')}
          </button>
        </div>
      </div>
      <ErrorMessage error={error} />

      <section className="card stack">
        <label className="checkbox-field">
          <input
            type="checkbox"
            checked={emailEnabled}
            disabled={busy}
            onChange={(event) =>
              void run(() => api.updateNotificationPreferences(event.target.checked))
            }
          />
          <span>{t('notifications.emailEnabled')}</span>
        </label>
      </section>

      <section className="stack">
        {items !== null && items.length === 0 && (
          <p className="muted">{t('notifications.empty')}</p>
        )}
        {(items ?? []).map((item) => (
          <article
            key={item.id}
            className={item.read_at ? 'card resource-item' : 'card resource-item unread-card'}
          >
            <div className="assignment-head">
              <div>
                <strong>{item.title}</strong>{' '}
                <span className="metadata">{formatDate(item.created_at)}</span>
                {item.body && <p className="resource-content">{item.body}</p>}
                {item.link && (
                  <Link to={item.link} className="back-link">
                    {t('notifications.openLink')}
                  </Link>
                )}
              </div>
              <div className="form-actions">
                {!item.read_at && (
                  <button
                    type="button"
                    className="btn btn-small btn-ghost"
                    disabled={busy}
                    onClick={() => void run(() => api.markNotificationRead(item.id))}
                  >
                    {t('notifications.markRead')}
                  </button>
                )}
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  disabled={busy}
                  onClick={() => void run(() => api.deleteNotification(item.id))}
                >
                  {t('common.delete')}
                </button>
              </div>
            </div>
          </article>
        ))}
      </section>
    </div>
  );
}
