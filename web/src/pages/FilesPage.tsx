import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { type ApiError, api, type CourseDetail, type CourseFile } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function FilesPage() {
  const { t, lang } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [files, setFiles] = useState<CourseFile[] | null>(null);
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const [courseData, fileData] = await Promise.all([
        api.getCourse(id),
        api.listCourseFiles(id),
      ]);
      setCourse(courseData);
      setFiles(fileData.files);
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

  const upload = async (event: FormEvent) => {
    event.preventDefault();
    if (!id || !file) return;
    setBusy(true);
    setError(null);
    try {
      await api.uploadCourseFile(id, { title, description, file });
      setTitle('');
      setDescription('');
      setFile(null);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const remove = async (fileId: string) => {
    if (!window.confirm(t('files.deleteConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteCourseFile(fileId);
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
          <h1>{t('files.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {course.can_manage && (
        <section className="card stack">
          <h2>{t('files.upload')}</h2>
          <form className="form" onSubmit={upload}>
            <label className="field">
              <span>{t('files.titleLabel')}</span>
              <input
                maxLength={200}
                value={title}
                onChange={(event) => setTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('files.descriptionLabel')}</span>
              <textarea
                rows={2}
                maxLength={2000}
                value={description}
                onChange={(event) => setDescription(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('files.fileLabel')}</span>
              <input
                required
                type="file"
                onChange={(event) => setFile(event.target.files?.[0] ?? null)}
              />
            </label>
            <p className="hint">{t('files.hint')}</p>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy || !file}>
                {t('files.uploadSubmit')}
              </button>
            </div>
          </form>
        </section>
      )}

      <section className="stack">
        {files !== null && files.length === 0 && <p className="muted">{t('files.empty')}</p>}
        {(files ?? []).map((item) => (
          <article key={item.id} className="card resource-item">
            <div className="assignment-head">
              <div>
                <strong>{item.title}</strong>
                <p className="metadata">
                  {item.file_name} · {Math.ceil(item.file_size / 1024)} KiB ·{' '}
                  {formatDate(item.created_at)}
                  {item.uploader_name ? ` · ${item.uploader_name}` : ''}
                </p>
                {item.description && <p className="resource-content">{item.description}</p>}
              </div>
              <div className="form-actions">
                <a
                  className="btn btn-small btn-primary"
                  href={api.courseFileDownloadUrl(item.id)}
                  download
                >
                  {t('files.download')}
                </a>
                {item.can_manage && (
                  <button
                    type="button"
                    className="btn btn-small btn-danger"
                    disabled={busy}
                    onClick={() => void remove(item.id)}
                  >
                    {t('common.delete')}
                  </button>
                )}
              </div>
            </div>
          </article>
        ))}
      </section>
    </div>
  );
}
