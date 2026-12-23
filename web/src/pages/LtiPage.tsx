import { useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { type ApiError, api, type CourseDetail, type LtiTool } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function LtiPage() {
  const { t } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [tools, setTools] = useState<LtiTool[] | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const [courseData, toolData] = await Promise.all([
        api.getCourse(id),
        api.listAvailableLtiTools(),
      ]);
      setCourse(courseData);
      setTools(toolData.tools);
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
  if (!id || !course) {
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
          <h1>{t('lti.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />
      <section className="stack">
        {tools !== null && tools.length === 0 && <p className="muted">{t('lti.empty')}</p>}
        {(tools ?? []).map((tool) => (
          <article key={tool.id} className="card resource-item">
            <div className="assignment-head">
              <div>
                <strong>{tool.name}</strong>
                <p className="metadata">
                  {t('lti.clientId')}: {tool.client_id}
                </p>
              </div>
              <div className="form-actions">
                <a
                  className="btn btn-primary"
                  href={api.ltiLaunchUrl(tool.id, id)}
                  target="_blank"
                  rel="noreferrer"
                >
                  {t('lti.launch')}
                </a>
              </div>
            </div>
          </article>
        ))}
      </section>
    </div>
  );
}
