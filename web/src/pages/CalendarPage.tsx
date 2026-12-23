import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { type ApiError, api, type CalendarEvent, type CourseDetail } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function CalendarPage() {
  const { t, lang } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [events, setEvents] = useState<CalendarEvent[] | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [startsAt, setStartsAt] = useState('');
  const [endsAt, setEndsAt] = useState('');

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const [courseData, eventData] = await Promise.all([api.getCourse(id), api.listCalendar(id)]);
      setCourse(courseData);
      setEvents(eventData.events);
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

  const formatDate = (iso: string) => {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'short' }).format(date);
  };

  const typeLabel = (type: CalendarEvent['type']) => {
    if (type === 'assignment') return t('calendar.assignmentDeadline');
    if (type === 'quiz') return t('calendar.quizDeadline');
    return t('calendar.event');
  };

  const createEvent = async (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    setBusy(true);
    setError(null);
    try {
      await api.createCalendarEvent(id, {
        title,
        description,
        starts_at: new Date(startsAt).toISOString(),
        ends_at: endsAt ? new Date(endsAt).toISOString() : '',
      });
      setTitle('');
      setDescription('');
      setStartsAt('');
      setEndsAt('');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const removeEvent = async (eventId: string) => {
    if (!window.confirm(t('calendar.deleteConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteCalendarEvent(eventId);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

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
          <h1>{t('calendar.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {course.can_manage && (
        <section className="card">
          <h2>{t('calendar.add')}</h2>
          <form className="form" onSubmit={createEvent}>
            <label className="field">
              <span>{t('calendar.titleLabel')}</span>
              <input
                required
                maxLength={200}
                value={title}
                onChange={(event) => setTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('calendar.descriptionLabel')}</span>
              <textarea
                rows={2}
                maxLength={5000}
                value={description}
                onChange={(event) => setDescription(event.target.value)}
              />
            </label>
            <div className="form-grid two-col-compact">
              <label className="field">
                <span>{t('calendar.startsLabel')}</span>
                <input
                  required
                  type="datetime-local"
                  value={startsAt}
                  onChange={(event) => setStartsAt(event.target.value)}
                />
              </label>
              <label className="field">
                <span>{t('calendar.endsLabel')}</span>
                <input
                  type="datetime-local"
                  value={endsAt}
                  onChange={(event) => setEndsAt(event.target.value)}
                />
              </label>
            </div>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('calendar.create')}
              </button>
            </div>
          </form>
        </section>
      )}

      <section className="stack">
        {events !== null && events.length === 0 && <p className="muted">{t('calendar.empty')}</p>}
        {(events ?? []).map((event) => (
          <article key={event.key} className="card resource-item">
            <div className="assignment-head">
              <div>
                <span className="badge">{typeLabel(event.type)}</span>{' '}
                <strong>{event.title}</strong>
                <p className="metadata">
                  {event.ends_at
                    ? t('calendar.fromTo', {
                        start: formatDate(event.starts_at),
                        end: formatDate(event.ends_at),
                      })
                    : formatDate(event.starts_at)}
                </p>
                {event.description && <p className="resource-content">{event.description}</p>}
              </div>
              {event.editable && course.can_manage && (
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  disabled={busy}
                  onClick={() => void removeEvent(event.id)}
                >
                  {t('calendar.delete')}
                </button>
              )}
            </div>
          </article>
        ))}
      </section>
    </div>
  );
}
