import { useCallback, useEffect, useState } from 'react';
import { Navigate, Route, Routes } from 'react-router-dom';
import { api, type MeResponse, setCSRFToken, setUnauthorizedHandler } from './api';
import { OfflineBanner } from './components/OfflineBanner';
import { Shell } from './components/Shell';
import { useI18n } from './i18n';
import { AccountPage } from './pages/AccountPage';
import { AdminPage } from './pages/AdminPage';
import { AuthPage } from './pages/AuthPage';
import { CalendarPage } from './pages/CalendarPage';
import { CompletionPage } from './pages/CompletionPage';
import { CoursePage } from './pages/CoursePage';
import { DashboardPage } from './pages/DashboardPage';
import { FilesPage } from './pages/FilesPage';
import { ForumsPage } from './pages/ForumsPage';
import { GradebookPage } from './pages/GradebookPage';
import { GroupsPage } from './pages/GroupsPage';
import { LtiPage } from './pages/LtiPage';
import { NotificationsPage } from './pages/NotificationsPage';
import { QuizzesPage } from './pages/QuizzesPage';
import { ReportsPage } from './pages/ReportsPage';
import { ResetPasswordPage } from './pages/ResetPasswordPage';
import { ScormPage } from './pages/ScormPage';
import { SearchPage } from './pages/SearchPage';

export default function App() {
  const { t } = useI18n();
  const [me, setMe] = useState<MeResponse | null>(null);
  const [loading, setLoading] = useState(true);

  const refresh = useCallback(async () => {
    try {
      const data = await api.me();
      setMe(data);
      setCSRFToken(data.csrf_token);
    } catch {
      setMe(null);
      setCSRFToken(null);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setMe(null);
      setCSRFToken(null);
    });
    void refresh();
    return () => setUnauthorizedHandler(null);
  }, [refresh]);

  const logout = async () => {
    try {
      await api.logout();
    } catch {
      // The session is cleared locally even if the request fails.
    }
    setMe(null);
    setCSRFToken(null);
  };

  if (loading) {
    return (
      <>
        <OfflineBanner />
        <div className="center-screen">
          <p className="muted">{t('common.loading')}</p>
        </div>
      </>
    );
  }

  if (!me) {
    return (
      <>
        <OfflineBanner />
        <Routes>
          <Route path="/reset-password" element={<ResetPasswordPage />} />
          <Route path="*" element={<AuthPage onAuthenticated={refresh} />} />
        </Routes>
      </>
    );
  }

  return (
    <>
      <OfflineBanner />
      <Routes>
        <Route element={<Shell me={me} onLogout={logout} />}>
          <Route index element={<DashboardPage role={me.role} />} />
          <Route path="courses/:id" element={<CoursePage />} />
          <Route path="courses/:id/quizzes" element={<QuizzesPage />} />
          <Route path="courses/:id/gradebook" element={<GradebookPage />} />
          <Route path="courses/:id/groups" element={<GroupsPage />} />
          <Route path="courses/:id/forums" element={<ForumsPage />} />
          <Route path="courses/:id/calendar" element={<CalendarPage />} />
          <Route path="courses/:id/files" element={<FilesPage />} />
          <Route path="courses/:id/completion" element={<CompletionPage />} />
          <Route path="courses/:id/reports" element={<ReportsPage />} />
          <Route path="courses/:id/scorm" element={<ScormPage />} />
          <Route path="courses/:id/lti" element={<LtiPage />} />
          <Route path="search" element={<SearchPage />} />
          <Route path="notifications" element={<NotificationsPage />} />
          <Route path="account" element={<AccountPage />} />
          <Route
            path="admin"
            element={me.role === 'owner' ? <AdminPage /> : <Navigate to="/" replace />}
          />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </>
  );
}
