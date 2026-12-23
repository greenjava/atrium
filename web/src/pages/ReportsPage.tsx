import { useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { type ApiError, api, type CourseReport } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function ReportsPage() {
  const { t } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [report, setReport] = useState<CourseReport | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      setReport(await api.getCourseReport(id));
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

  if (loading) return <p className="muted">{t('common.loading')}</p>;
  if (!id || !report) {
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
          <h1>{t('reports.title')}</h1>
          <p className="muted">{report.course_title}</p>
        </div>
        <a href={api.courseReportCsvUrl(id)} className="btn btn-primary" download>
          {t('reports.exportCsv')}
        </a>
      </div>
      <ErrorMessage error={error} />

      <section className="card stack">
        <div className="badges">
          <span className="badge">
            {t('reports.students')}: {report.summary.student_count}
          </span>
          <span className="badge">
            {t('reports.assignments')}: {report.summary.assignment_count}
          </span>
          <span className="badge">
            {t('reports.quizzes')}: {report.summary.quiz_count}
          </span>
          <span className="badge badge-accent">
            {t('reports.average')}: {report.summary.average_percentage}%
          </span>
        </div>
      </section>

      <section className="card stack">
        <h2>{t('reports.studentGrades')}</h2>
        {report.students.length === 0 ? (
          <p className="muted">{t('reports.noStudents')}</p>
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.name')}</th>
                  {report.items.map((item) => (
                    <th key={item.key}>
                      {item.title}
                      <div className="muted">/{item.max_score}</div>
                    </th>
                  ))}
                  <th>{t('reports.total')}</th>
                  <th>{t('reports.percentage')}</th>
                </tr>
              </thead>
              <tbody>
                {report.students.map((student) => (
                  <tr key={student.user_id}>
                    <td>
                      <strong>{student.display_name || student.user_id}</strong>
                      <div className="muted">{student.email}</div>
                    </td>
                    {report.items.map((item) => (
                      <td key={item.key}>
                        {student.scores[item.key] === undefined ? '—' : student.scores[item.key]}
                      </td>
                    ))}
                    <td>
                      {student.total_earned}/{student.total_max}
                    </td>
                    <td>{student.percentage}%</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card stack">
        <h2>{t('reports.assignments')}</h2>
        {report.assignments.length === 0 ? (
          <p className="muted">{t('reports.empty')}</p>
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('reports.titleLabel')}</th>
                  <th>{t('reports.submitted')}</th>
                  <th>{t('reports.graded')}</th>
                  <th>{t('reports.rate')}</th>
                </tr>
              </thead>
              <tbody>
                {report.assignments.map((item) => (
                  <tr key={item.id}>
                    <td>{item.title}</td>
                    <td>{item.submitted}</td>
                    <td>{item.graded}</td>
                    <td>{item.submission_rate}%</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card stack">
        <h2>{t('reports.quizzes')}</h2>
        {report.quizzes.length === 0 ? (
          <p className="muted">{t('reports.empty')}</p>
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('reports.titleLabel')}</th>
                  <th>{t('reports.attempts')}</th>
                  <th>{t('reports.averageScore')}</th>
                  <th>{t('reports.passed')}</th>
                </tr>
              </thead>
              <tbody>
                {report.quizzes.map((quiz) => (
                  <tr key={quiz.id}>
                    <td>{quiz.title}</td>
                    <td>{quiz.attempts}</td>
                    <td>{quiz.average_score}</td>
                    <td>{quiz.passed}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}
