import { useEffect, useState } from 'react';
import { NavLink, Outlet } from 'react-router-dom';
import { api, type MeResponse } from '../api';
import { type Lang, useI18n } from '../i18n';

interface ShellProps {
  me: MeResponse;
  onLogout: () => void;
}

export function Shell({ me, onLogout }: ShellProps) {
  const { t, lang, setLang } = useI18n();
  const [unread, setUnread] = useState(0);

  useEffect(() => {
    let active = true;
    const refresh = () => {
      api
        .unreadNotificationCount()
        .then((data) => {
          if (active) setUnread(data.count);
        })
        .catch(() => undefined);
    };
    refresh();
    const timer = window.setInterval(refresh, 60000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, []);

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="topbar-inner">
          <NavLink to="/" className="brand" aria-label={t('app.name')}>
            <span className="brand-mark" aria-hidden="true">
              A
            </span>
            <span>{t('app.name')}</span>
          </NavLink>
          <nav className="topnav" aria-label="Main">
            <NavLink to="/" end className="nav-link">
              {t('nav.courses')}
            </NavLink>
            {me.role === 'owner' && (
              <NavLink to="/admin" className="nav-link">
                {t('nav.admin')}
              </NavLink>
            )}
            <NavLink to="/notifications" className="nav-link">
              {t('nav.notifications')}
              {unread > 0 && <span className="badge badge-accent nav-badge">{unread}</span>}
            </NavLink>
            <NavLink to="/account" className="nav-link">
              {t('nav.account')}
            </NavLink>
          </nav>
          <div className="topbar-actions">
            <label className="lang-select">
              <span className="sr-only">{t('nav.language')}</span>
              <select
                value={lang}
                onChange={(event) => setLang(event.target.value as Lang)}
                aria-label={t('nav.language')}
              >
                <option value="en">EN</option>
                <option value="fr">FR</option>
              </select>
            </label>
            <span className="user-chip">
              <span className="user-name">{me.user.display_name}</span>
              <span className={`role-pill role-${me.role}`}>{t(`roles.${me.role}`)}</span>
            </span>
            <button type="button" className="btn btn-ghost" onClick={onLogout}>
              {t('nav.logout')}
            </button>
          </div>
        </div>
      </header>
      <main className="page">
        <Outlet />
      </main>
    </div>
  );
}
