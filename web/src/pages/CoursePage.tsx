import { type FormEvent, useCallback, useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import {
  type Announcement,
  type ApiError,
  type Assignment,
  api,
  type Cohort,
  type CourseDetail,
  type PluginWidget,
  type Resource,
  type ResourceType,
} from '../api';
import { AssignmentCard } from '../components/AssignmentCard';
import { ErrorMessage } from '../components/ErrorMessage';
import { Markdown } from '../components/Markdown';
import { PluginWidgets } from '../components/PluginWidgets';
import { useI18n } from '../i18n';

export function CoursePage() {
  const { t, lang } = useI18n();
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();

  const [detail, setDetail] = useState<CourseDetail | null>(null);
  const [announcements, setAnnouncements] = useState<Announcement[] | null>(null);
  const [assignments, setAssignments] = useState<Assignment[] | null>(null);
  const [widgets, setWidgets] = useState<PluginWidget[]>([]);
  const [cohorts, setCohorts] = useState<Cohort[]>([]);
  const [cohortId, setCohortId] = useState('');
  const [cohortRole, setCohortRole] = useState<'student' | 'teacher'>('student');
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const [sectionTitle, setSectionTitle] = useState('');
  const [resourceSectionId, setResourceSectionId] = useState('');
  const [resourceType, setResourceType] = useState<ResourceType>('page');
  const [resourceTitle, setResourceTitle] = useState('');
  const [resourceContent, setResourceContent] = useState('');
  const [resourceURL, setResourceURL] = useState('');
  const [resourceFile, setResourceFile] = useState<File | null>(null);
  const [enrolEmail, setEnrolEmail] = useState('');
  const [enrolRole, setEnrolRole] = useState<'student' | 'teacher'>('student');
  const [editTitle, setEditTitle] = useState('');
  const [editSummary, setEditSummary] = useState('');
  const [annTitle, setAnnTitle] = useState('');
  const [annBody, setAnnBody] = useState('');
  const [assignTitle, setAssignTitle] = useState('');
  const [assignDescription, setAssignDescription] = useState('');
  const [assignDueAt, setAssignDueAt] = useState('');
  const [assignMaxScore, setAssignMaxScore] = useState('100');
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const data = await api.getCourse(id);
      const [annData, assignData, widgetData] = await Promise.all([
        api.listAnnouncements(id),
        api.listAssignments(id),
        api.getCourseWidgets(id).catch(() => ({ widgets: [] as PluginWidget[] })),
      ]);
      setDetail(data);
      setAnnouncements(annData.announcements);
      setAssignments(assignData.assignments);
      setWidgets(widgetData.widgets);
      if (data.can_manage) {
        const cohortData = await api.listCohorts();
        setCohorts(cohortData.cohorts);
        setCohortId((current) => current || (cohortData.cohorts[0]?.id ?? ''));
      } else {
        setCohorts([]);
      }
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
    if (resourceType === 'image') {
      if (!resourceFile) return;
      const formData = new FormData();
      formData.append('section_id', selectedSectionId);
      formData.append('title', resourceTitle);
      formData.append('file', resourceFile);
      void run(
        () => api.uploadImageResource(id, formData),
        () => {
          setResourceTitle('');
          setResourceFile(null);
        },
      );
      return;
    }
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

  const createAnnouncement = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    void run(
      () => api.createAnnouncement(id, { title: annTitle, body: annBody }),
      () => {
        setAnnTitle('');
        setAnnBody('');
      },
    );
  };

  const deleteAnnouncement = (announcementId: string) => {
    if (!window.confirm(t('announcements.deleteConfirm'))) return;
    void run(() => api.deleteAnnouncement(announcementId));
  };

  const createAssignment = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    const dueAt = assignDueAt ? new Date(assignDueAt).toISOString() : '';
    void run(
      () =>
        api.createAssignment(id, {
          title: assignTitle,
          description: assignDescription,
          due_at: dueAt,
          max_score: Number(assignMaxScore),
        }),
      () => {
        setAssignTitle('');
        setAssignDescription('');
        setAssignDueAt('');
        setAssignMaxScore('100');
      },
    );
  };

  const enrolCohort = (event: FormEvent) => {
    event.preventDefault();
    if (!id || !cohortId) return;
    void run(() => api.enrolCohort(id, { cohort_id: cohortId, role: cohortRole }));
  };

  const formatDate = (iso: string) => {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'short' }).format(date);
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
        <div className="form-actions">
          <Link to={`/courses/${detail.id}/forums`} className="btn btn-ghost">
            {t('forums.open')}
          </Link>
          <Link to={`/courses/${detail.id}/calendar`} className="btn btn-ghost">
            {t('calendar.open')}
          </Link>
          <Link to={`/courses/${detail.id}/files`} className="btn btn-ghost">
            {t('files.open')}
          </Link>
          <Link to={`/courses/${detail.id}/completion`} className="btn btn-ghost">
            {t('completion.open')}
          </Link>
          <Link to={`/courses/${detail.id}/scorm`} className="btn btn-ghost">
            {t('scorm.open')}
          </Link>
          <Link to={`/courses/${detail.id}/lti`} className="btn btn-ghost">
            {t('lti.open')}
          </Link>
          {detail.can_manage && (
            <Link to={`/courses/${detail.id}/reports`} className="btn btn-ghost">
              {t('reports.open')}
            </Link>
          )}
          {detail.can_manage && (
            <Link to={`/courses/${detail.id}/groups`} className="btn btn-ghost">
              {t('groups.open')}
            </Link>
          )}
          <Link to={`/courses/${detail.id}/gradebook`} className="btn btn-ghost">
            {t('gradebook.open')}
          </Link>
          <Link to={`/courses/${detail.id}/quizzes`} className="btn btn-ghost">
            {t('quizzes.open')}
          </Link>
          {detail.can_manage && (
            <button type="button" className="btn btn-danger" onClick={deleteCourse} disabled={busy}>
              {t('course.deleteCourse')}
            </button>
          )}
        </div>
      </header>

      <PluginWidgets widgets={widgets} />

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

      <section aria-labelledby="announcements-heading" className="stack">
        <h2 id="announcements-heading">{t('announcements.title')}</h2>
        {announcements !== null && announcements.length === 0 && (
          <p className="muted">{t('announcements.empty')}</p>
        )}
        {(announcements ?? []).map((announcement) => (
          <article key={announcement.id} className="card announcement-card">
            <div className="assignment-head">
              <div>
                <h3>{announcement.title}</h3>
                <p className="metadata">
                  {announcement.author_name || announcement.author_id} ·{' '}
                  {formatDate(announcement.created_at)}
                </p>
              </div>
              {detail.can_manage && (
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  disabled={busy}
                  onClick={() => deleteAnnouncement(announcement.id)}
                >
                  {t('announcements.delete')}
                </button>
              )}
            </div>
            <Markdown>{announcement.body}</Markdown>
          </article>
        ))}
        {detail.can_manage && (
          <form className="card form" onSubmit={createAnnouncement}>
            <h3>{t('announcements.add')}</h3>
            <label className="field">
              <span>{t('announcements.titleLabel')}</span>
              <input
                required
                maxLength={200}
                value={annTitle}
                onChange={(event) => setAnnTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('announcements.bodyLabel')}</span>
              <textarea
                required
                rows={3}
                maxLength={20000}
                value={annBody}
                onChange={(event) => setAnnBody(event.target.value)}
              />
              <span className="hint">{t('common.markdownHint')}</span>
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('announcements.submit')}
              </button>
            </div>
          </form>
        )}
      </section>

      <section aria-labelledby="assignments-heading" className="stack">
        <h2 id="assignments-heading">{t('assignments.title')}</h2>
        {assignments !== null && assignments.length === 0 && (
          <p className="muted">{t('assignments.empty')}</p>
        )}
        {(assignments ?? []).map((assignment) => (
          <AssignmentCard
            key={assignment.id}
            assignment={assignment}
            canSubmit={detail.enrolled}
            onChanged={load}
            formatDate={formatDate}
          />
        ))}
        {detail.can_manage && (
          <form className="card form" onSubmit={createAssignment}>
            <h3>{t('assignments.add')}</h3>
            <label className="field">
              <span>{t('assignments.titleLabel')}</span>
              <input
                required
                maxLength={200}
                value={assignTitle}
                onChange={(event) => setAssignTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('assignments.descriptionLabel')}</span>
              <textarea
                rows={3}
                maxLength={10000}
                value={assignDescription}
                onChange={(event) => setAssignDescription(event.target.value)}
              />
              <span className="hint">{t('common.markdownHint')}</span>
            </label>
            <div className="form-grid two-col-compact">
              <label className="field">
                <span>{t('assignments.dueLabel')}</span>
                <input
                  type="datetime-local"
                  value={assignDueAt}
                  onChange={(event) => setAssignDueAt(event.target.value)}
                />
              </label>
              <label className="field">
                <span>{t('assignments.maxScoreLabel')}</span>
                <input
                  required
                  type="number"
                  min={1}
                  max={1000}
                  step={1}
                  value={assignMaxScore}
                  onChange={(event) => setAssignMaxScore(event.target.value)}
                />
              </label>
            </div>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('assignments.submit')}
              </button>
            </div>
          </form>
        )}
      </section>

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
                        {resource.type === 'page' && t('course.typePage')}
                        {resource.type === 'url' && t('course.typeURL')}
                        {resource.type === 'image' && t('course.typeImage')}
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
                      <Markdown>{resource.content}</Markdown>
                    )}
                    {resource.type === 'url' && resource.url && (
                      <a
                        className="resource-link"
                        href={resource.url}
                        target="_blank"
                        rel="noreferrer noopener"
                      >
                        {resource.url}
                      </a>
                    )}
                    {resource.type === 'image' && (
                      <a
                        className="resource-image-link"
                        href={`/api/v1/courses/${detail.id}/resources/${resource.id}/image?size=original`}
                        target="_blank"
                        rel="noreferrer noopener"
                        title={resource.title}
                      >
                        <img
                          className="resource-thumbnail"
                          src={`/api/v1/courses/${detail.id}/resources/${resource.id}/image?size=thumb`}
                          alt={resource.title}
                          loading="lazy"
                        />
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
                  <option value="image">{t('course.typeImage')}</option>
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
                  <span className="hint">{t('common.markdownHint')}</span>
                </label>
              ) : resourceType === 'url' ? (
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
              ) : (
                <label className="field">
                  <span>{t('course.imageFileLabel')}</span>
                  <input
                    required
                    type="file"
                    accept="image/png,image/jpeg,image/gif,image/webp"
                    onChange={(event) => setResourceFile(event.target.files?.[0] ?? null)}
                  />
                  <span className="hint">{t('course.imageHint')}</span>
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
          {cohorts.length > 0 && (
            <form className="form form-inline" onSubmit={enrolCohort}>
              <label className="field">
                <span>{t('groups.cohortLabel')}</span>
                <select value={cohortId} onChange={(event) => setCohortId(event.target.value)}>
                  {cohorts.map((cohort) => (
                    <option key={cohort.id} value={cohort.id}>
                      {cohort.name} ({cohort.member_count})
                    </option>
                  ))}
                </select>
              </label>
              <label className="field">
                <span>{t('course.enrolRole')}</span>
                <select
                  value={cohortRole}
                  onChange={(event) => setCohortRole(event.target.value as 'student' | 'teacher')}
                >
                  <option value="student">{t('roles.student')}</option>
                  <option value="teacher">{t('roles.teacher')}</option>
                </select>
              </label>
              <div className="form-actions">
                <button type="submit" className="btn btn-ghost" disabled={busy}>
                  {t('groups.enrolCohortSubmit')}
                </button>
              </div>
            </form>
          )}
          {cohorts.length === 0 && <p className="hint">{t('groups.noCohorts')}</p>}
          {(detail.enrolments ?? []).length === 0 ? (
            <p className="muted">{t('course.noMembers')}</p>
          ) : (
            <ul className="member-list">
              {(detail.enrolments ?? []).map((member) => (
                <li key={member.user_id} className="member-item">
                  <div>
                    <strong>{member.display_name}</strong>
                    <span className="muted"> · {member.email}</span>{' '}
                    <span className={`role-pill role-${member.role}`}>
                      {t(`roles.${member.role}`)}
                    </span>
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
