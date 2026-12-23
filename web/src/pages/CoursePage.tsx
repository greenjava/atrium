import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { api, ApiError, type CourseDetail, type Resource, type ResourceType } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function CoursePage() {
  const { t } = useI18n();
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();

  const [detail, setDetail] = useState<CourseDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const [sectionTitle, setSectionTitle] = useState('');
  const [resourceSectionId, setResourceSectionId] = useState('');
  const [resourceType, setResourceType] = useState<ResourceType>('page');
  const [resourceTitle, setResourceTitle] = useState('');
  const [resourceContent, setResourceContent] = useState('');
  const [resourceURL, setResourceURL] = useState('');
  const [enrolEmail, setEnrolEmail] = useState('');
  const [enrolRole, setEnrolRole] = useState<'student' | 'teacher'>('student');
  const [editTitle, setEditTitle] = useState('');
  const [editSummary, setEditSummary] = useState('');
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const data = await api.getCourse(id);
      setDetail(data);
      setEditTitle(data.title);
      setEditSummary(data.summary);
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

  const resourcesBySection = useMemo(() => {
    const groups = new Map<string, Resource[]>();
    if (!detail) return groups;
    for (const section of detail.sections) {
      groups.set(section.id, []);
    }
    for (const resource of detail.resources) {
      const list = groups.get(resource.section_id);
      if (list) list.push(resource);
      else groups.set(resource.section_id, [resource]);
    }
    return groups;
  }, [detail]);

  const selectedSectionId = resourceSectionId || detail?.sections[0]?.id || '';

  const run = async (action: () => Promise<unknown>, onSuccess?: () => void) => {
    setBusy(true);
    setError(null);
    try {
      await action();
      onSuccess?.();
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const addSection = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    void run(
      () => api.createSection(id, { title: sectionTitle }),
      () => setSectionTitle(''),
    );
  };

  const addResource = (event: FormEvent) => {
    event.preventDefault();
    if (!id || !selectedSectionId) return;
    const input =
      resourceType === 'page'
        ? {
            section_id: selectedSectionId,
            type: resourceType,
            title: resourceTitle,
            content: resourceContent,
          }
        : {
            section_id: selectedSectionId,
            type: resourceType,
            title: resourceTitle,
            url: resourceURL,
          };
    void run(
      () => api.createResource(id, input),
      () => {
        setResourceTitle('');
        setResourceContent('');
        setResourceURL('');
      },
    );
  };

  const enrol = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    void run(
      () => api.enrol(id, { email: enrolEmail, role: enrolRole }),
      () => setEnrolEmail(''),
    );
  };

  const saveCourse = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    void run(() => api.updateCourse(id, { title: editTitle, summary: editSummary }));
  };

  const deleteCourse = () => {
    if (!id) return;
    if (!window.confirm(t('course.deleteConfirm'))) return;
    setBusy(true);
    setError(null);
    api
      .deleteCourse(id)
      .then(() => navigate('/'))
      .catch((err) => setError(err instanceof Error ? err : new Error(t('common.error'))))
      .finally(() => setBusy(false));
  };

  if (loading) {
    return <p className="muted">{t('common.loading')}</p>;
  }
  if (!detail) {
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
      <Link to="/" className="back-link">
        ← {t('course.back')}
      </Link>
      <ErrorMessage error={error} />

      <header className="page-header">
        <div>
          <h1>{detail.title}</h1>
          {detail.summary && <p className="muted">{detail.summary}</p>}
        </div>
        {detail.can_manage && (
          <button type="button" className="btn btn-danger" onClick={deleteCourse} disabled={busy}>
            {t('course.deleteCourse')}
          </button>
        )}
      </header>

      {detail.can_manage && (
        <section className="card" aria-labelledby="edit-course-heading">
          <h2 id="edit-course-heading">{t('course.edit')}</h2>
          <form className="form form-grid" onSubmit={saveCourse}>
            <label className="field">
              <span>{t('course.editTitle')}</span>
              <input
                required
                maxLength={200}
                value={editTitle}
                onChange={(event) => setEditTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('course.editSummary')}</span>
              <textarea
                rows={2}
                maxLength={2000}
                value={editSummary}
                onChange={(event) => setEditSummary(event.target.value)}
              />
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('course.save')}
              </button>
            </div>
          </form>
        </section>
      )}

      <section aria-labelledby="sections-heading" className="stack">
        <h2 id="sections-heading">{t('course.sections')}</h2>
        {detail.sections.length === 0 && <p className="muted">{t('course.emptySections')}</p>}
        {detail.sections.map((section) => {
          const resources = resourcesBySection.get(section.id) ?? [];
          return (
            <article key={section.id} className="card section-card">
              <h3>{section.title}</h3>
              <h4 className="sr-only">{t('course.resources')}</h4>
              {resources.length === 0 && <p className="muted">{t('course.noResources')}</p>}
              <ul className="resource-list">
                {resources.map((resource) => (
                  <li key={resource.id} className="resource-item">
                    <div className="resource-head">
                      <span className="badge">
                        {resource.type === 'page' ? t('course.typePage') : t('course.typeURL')}
                      </span>
                      <strong>{resource.title}</strong>
                      {detail.can_manage && (
                        <button
                          type="button"
                          className="btn btn-small btn-ghost"
                          disabled={busy}
                          onClick={() => {
                            if (!id) return;
                            void run(() => api.deleteResource(id, resource.id));
                          }}
                        >
                          {t('course.deleteResource')}
                        </button>
                      )}
                    </div>
                    {resource.type === 'page' && resource.content && (
                      <p className="resource-content">{resource.content}</p>
                    )}
                    {resource.type === 'url' && resource.url && (
                      <a className="resource-link" href={resource.url} target="_blank" rel="noreferrer noopener">
                        {resource.url}
                      </a>
                    )}
                  </li>
                ))}
              </ul>
            </article>
          );
        })}
      </section>

      {detail.can_manage && (
        <div className="two-col">
          <section className="card" aria-labelledby="add-section-heading">
            <h2 id="add-section-heading">{t('course.addSection')}</h2>
            <form className="form" onSubmit={addSection}>
              <label className="field">
                <span>{t('course.sectionTitle')}</span>
                <input
                  required
                  maxLength={150}
                  value={sectionTitle}
                  onChange={(event) => setSectionTitle(event.target.value)}
                />
              </label>
              <div className="form-actions">
                <button type="submit" className="btn btn-primary" disabled={busy}>
                  {t('course.add')}
                </button>
              </div>
            </form>
          </section>

          <section className="card" aria-labelledby="add-resource-heading">
            <h2 id="add-resource-heading">{t('course.addResource')}</h2>
            <form className="form" onSubmit={addResource}>
              {detail.sections.length > 0 && (
                <label className="field">
                  <span>{t('course.sections')}</span>
                  <select
                    value={selectedSectionId}
                    onChange={(event) => setResourceSectionId(event.target.value)}
                  >
                    {detail.sections.map((section) => (
                      <option key={section.id} value={section.id}>
                        {section.title}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              <label className="field">
                <span>{t('course.resourceType')}</span>
                <select
                  value={resourceType}
                  onChange={(event) => setResourceType(event.target.value as ResourceType)}
                >
                  <option value="page">{t('course.typePage')}</option>
                  <option value="url">{t('course.typeURL')}</option>
                </select>
              </label>
              <label className="field">
                <span>{t('course.resourceTitle')}</span>
                <input
                  required
                  maxLength={200}
                  value={resourceTitle}
                  onChange={(event) => setResourceTitle(event.target.value)}
                />
              </label>
              {resourceType === 'page' ? (
                <label className="field">
                  <span>{t('course.content')}</span>
                  <textarea
                    required
                    rows={4}
                    maxLength={100000}
                    value={resourceContent}
                    onChange={(event) => setResourceContent(event.target.value)}
                  />
                </label>
              ) : (
                <label className="field">
                  <span>{t('course.url')}</span>
                  <input
                    required
                    type="url"
                    placeholder="https://"
                    value={resourceURL}
                    onChange={(event) => setResourceURL(event.target.value)}
                  />
                </label>
              )}
              <div className="form-actions">
                <button
                  type="submit"
                  className="btn btn-primary"
                  disabled={busy || detail.sections.length === 0}
                >
                  {t('course.createResource')}
                </button>
              </div>
            </form>
          </section>
        </div>
      )}

      {detail.can_manage && (
        <section className="card" aria-labelledby="members-heading">
          <h2 id="members-heading">{t('course.members')}</h2>
          <form className="form form-inline" onSubmit={enrol}>
            <label className="field">
              <span>{t('course.enrolEmail')}</span>
              <input
                required
                type="email"
                value={enrolEmail}
                onChange={(event) => setEnrolEmail(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('course.enrolRole')}</span>
              <select
                value={enrolRole}
                onChange={(event) => setEnrolRole(event.target.value as 'student' | 'teacher')}
              >
                <option value="student">{t('roles.student')}</option>
                <option value="teacher">{t('roles.teacher')}</option>
              </select>
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('course.enrolSubmit')}
              </button>
            </div>
          </form>
          {(detail.enrolments ?? []).length === 0 ? (
            <p className="muted">{t('course.noMembers')}</p>
          ) : (
            <ul className="member-list">
              {(detail.enrolments ?? []).map((member) => (
                <li key={member.user_id} className="member-item">
                  <div>
                    <strong>{member.display_name}</strong>
                    <span className="muted"> · {member.email}</span>{' '}
                    <span className={`role-pill role-${member.role}`}>{t(`roles.${member.role}`)}</span>
                  </div>
                  <button
                    type="button"
                    className="btn btn-small btn-ghost"
                    disabled={busy}
                    onClick={() => {
                      if (!id) return;
                      void run(() => api.unenrol(id, member.user_id));
                    }}
                  >
                    {t('course.remove')}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}
    </div>
  );
}
