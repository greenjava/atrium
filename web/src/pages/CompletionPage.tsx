import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import {
  type ApiError,
  api,
  type CompletionReport,
  type CompletionSettings,
  type CourseDetail,
} from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function CompletionPage() {
  const { t, lang } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [report, setReport] = useState<CompletionReport | null>(null);
  const [settings, setSettings] = useState<CompletionSettings | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const [courseData, reportData] = await Promise.all([
        api.getCourse(id),
        api.getCompletion(id),
      ]);
      setCourse(courseData);
      setReport(reportData);
      setSettings(reportData.settings);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setLoading(false);
    }
  }, [id, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const saveSettings = async (event: FormEvent) => {
    event.preventDefault();
    if (!id || !settings) return;
    setBusy(true);
    setError(null);
    try {
      await api.updateCompletionSettings(id, settings);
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

  if (loading) return <p className="muted">{t('common.loading')}</p>;
  if (!id || !course || !report || !settings) {
    return (
      <div className="stack">
        <Link to="/" className="back-link">
          ← {t('course.back')}
        </Link>
        <ErrorMessage error={error} />
      </div>
    );
  }

  return (
    <div className="stack-lg">
      <Link to={`/courses/${id}`} className="back-link">
        ← {t('course.back')}
      </Link>
      <div className="page-header">
        <div>
          <h1>{t('completion.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {course.can_manage && (
        <section className="card stack">
          <h2>{t('completion.settings')}</h2>
          <form className="form" onSubmit={saveSettings}>
            <label className="checkbox-field">
              <input
                type="checkbox"
                checked={settings.enabled}
                onChange={(event) => setSettings({ ...settings, enabled: event.target.checked })}
              />
              <span>{t('completion.enabled')}</span>
            </label>
            <label className="checkbox-field">
              <input
                type="checkbox"
                checked={settings.require_assignments}
                onChange={(event) =>
                  setSettings({ ...settings, require_assignments: event.target.checked })
                }
              />
              <span>{t('completion.requireAssignments')}</span>
            </label>
            <label className="checkbox-field">
              <input
                type="checkbox"
                checked={settings.require_quizzes}
                onChange={(event) =>
                  setSettings({ ...settings, require_quizzes: event.target.checked })
                }
              />
              <span>{t('completion.requireQuizzes')}</span>
            </label>
            <label className="field">
              <span>{t('completion.minGrade')}</span>
              <input
                type="number"
                min={0}
                max={100}
                step={1}
                value={settings.min_grade_percent}
                onChange={(event) =>
                  setSettings({ ...settings, min_grade_percent: Number(event.target.value) })
                }
              />
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('common.save')}
              </button>
            </div>
          </form>
        </section>
      )}

      {!course.can_manage && report.students[0] && (
        <section className="card stack">
          <p>
            <span className={report.students[0].complete ? 'badge badge-accent' : 'badge'}>
              {report.students[0].complete ? t('completion.completed') : t('completion.inProgress')}
            </span>
          </p>
          {!report.enabled && <p className="muted">{t('completion.disabled')}</p>}
          {report.students[0].completed_at && (
            <p className="metadata">
              {t('completion.completedAt', {
                date: formatDate(report.students[0].completed_at),
              })}
            </p>
          )}
        </section>
      )}

      {course.can_manage && (
        <section className="card stack">
          <div className="badges">
            <span className="badge">
              {t('completion.students')}: {report.student_count}
            </span>
            <span className="badge badge-accent">
              {t('completion.completedCount')}: {report.completed_count}
            </span>
          </div>
          {report.students.length === 0 && <p className="muted">{t('completion.noStudents')}</p>}
          {report.students.length > 0 && (
            <div className="table-wrap">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>{t('completion.student')}</th>
                    <th>{t('completion.status')}</th>
                    <th>{t('completion.assignments')}</th>
                    <th>{t('completion.quizzes')}</th>
                    <th>{t('completion.grade')}</th>
                    <th>{t('completion.completedAtLabel')}</th>
                  </tr>
                </thead>
                <tbody>
                  {report.students.map((student) => (
                    <tr key={student.user_id}>
                      <td>
                        <strong>{student.display_name || student.user_id}</strong>
                        <div className="muted">{student.email}</div>
                      </td>
                      <td>
                        <span className={student.complete ? 'badge badge-accent' : 'badge'}>
                          {student.complete
                            ? t('completion.completed')
                            : t('completion.inProgress')}
                        </span>
                      </td>
                      <td>
                        {student.assignments_submitted}/{student.assignment_total}
                      </td>
                      <td>
                        {student.quizzes_passed}/{student.quiz_total}
                      </td>
                      <td>{student.grade_percentage}%</td>
                      <td>{student.completed_at ? formatDate(student.completed_at) : '—'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
    </div>
  );
}
