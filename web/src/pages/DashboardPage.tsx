import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { type ApiError, api, type CourseSummary, type PluginWidget } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { PluginWidgets } from '../components/PluginWidgets';
import { useI18n } from '../i18n';

export function DashboardPage({ role }: { role: string }) {
  const { t } = useI18n();
  const navigate = useNavigate();
  const canCreate = role === 'owner' || role === 'teacher';
  const [courses, setCourses] = useState<CourseSummary[] | null>(null);
  const [widgets, setWidgets] = useState<PluginWidget[]>([]);
  const [loadError, setLoadError] = useState<ApiError | Error | null>(null);
  const [title, setTitle] = useState('');
  const [summary, setSummary] = useState('');
  const [createError, setCreateError] = useState<ApiError | Error | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const [data, widgetData] = await Promise.all([
        api.listCourses(),
        api.getDashboardWidgets().catch(() => ({ widgets: [] as PluginWidget[] })),
      ]);
      setCourses(data.courses);
      setWidgets(widgetData.widgets);
      setLoadError(null);
    } catch (err) {
      setLoadError(err instanceof Error ? err : new Error(t('common.error')));
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  const createCourse = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setCreateError(null);
    try {
      const detail = await api.createCourse({ title, summary });
      navigate(`/courses/${detail.id}`);
    } catch (err) {
      setCreateError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="stack-lg">
      <div className="page-header">
        <div>
          <h1>{t('dashboard.title')}</h1>
          <p className="muted">{t('dashboard.subtitle')}</p>
        </div>
      </div>

      <PluginWidgets widgets={widgets} />

      {canCreate && (
        <section className="card" aria-labelledby="create-course-heading">
          <h2 id="create-course-heading">{t('dashboard.createTitle')}</h2>
          <form className="form form-grid" onSubmit={createCourse}>
            <ErrorMessage error={createError} />
            <label className="field">
              <span>{t('dashboard.titleLabel')}</span>
              <input
                required
                maxLength={200}
                value={title}
                onChange={(event) => setTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('dashboard.summaryLabel')}</span>
              <textarea
                rows={2}
                maxLength={2000}
                value={summary}
                onChange={(event) => setSummary(event.target.value)}
              />
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('dashboard.create')}
              </button>
            </div>
          </form>
        </section>
      )}

      <section aria-labelledby="courses-heading">
        <h2 id="courses-heading" className="sr-only">
          {t('dashboard.title')}
        </h2>
        <ErrorMessage error={loadError} />
        {courses === null && !loadError && <p className="muted">{t('common.loading')}</p>}
        {courses !== null && courses.length === 0 && (
          <div className="empty-state">
            {canCreate ? t('dashboard.empty') : t('dashboard.emptyStudent')}
          </div>
        )}
        {courses !== null && courses.length > 0 && (
          <div className="card-grid">
            {courses.map((course) => (
              <article key={course.id} className="card course-card">
                <Link className="course-card-link" to={`/courses/${course.id}`}>
                  <h3>{course.title}</h3>
                  {course.summary && <p className="muted">{course.summary}</p>}
                  <div className="badges">
                    {course.enrolled && <span className="badge">{t('dashboard.enrolled')}</span>}
                    {course.can_manage && (
                      <span className="badge badge-accent">{t('dashboard.managing')}</span>
                    )}
                  </div>
                </Link>
              </article>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}
