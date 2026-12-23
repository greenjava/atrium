import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import {
  type ApiError,
  api,
  type CourseDetail,
  type ScormAttempt,
  type ScormItem,
  type ScormPackage,
} from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

function firstLaunchableItem(items: ScormItem[] | undefined): ScormItem | null {
  for (const item of items ?? []) {
    if (item.launch_path) return item;
    const nested = firstLaunchableItem(item.items);
    if (nested) return nested;
  }
  return null;
}

function countLaunchableItems(items: ScormItem[] | undefined): number {
  let total = 0;
  for (const item of items ?? []) {
    if (item.launch_path) total += 1;
    total += countLaunchableItems(item.items);
  }
  return total;
}

interface ScormTocProps {
  items: ScormItem[];
  activeItemId: string | null;
  attempt: ScormAttempt | null;
  onSelect: (itemId: string) => void;
  depth?: number;
}

function ScormToc({ items, activeItemId, attempt, onSelect, depth = 0 }: ScormTocProps) {
  const { t } = useI18n();
  return (
    <ul className="scorm-toc">
      {items.map((item) => {
        const summary = attempt?.items?.find((entry) => entry.item_id === item.id);
        return (
          <li key={item.id}>
            <div className="scorm-toc-row" style={{ paddingLeft: `${depth * 1.25}rem` }}>
              {item.launch_path ? (
                <button
                  type="button"
                  className={`btn btn-small ${item.id === activeItemId ? 'btn-primary' : 'btn-ghost'}`}
                  onClick={() => onSelect(item.id)}
                >
                  {item.title}
                </button>
              ) : (
                <strong>{item.title}</strong>
              )}
              {item.launch_path && (
                <span className="metadata">
                  {summary
                    ? `${summary.status}${
                        summary.max_score > 0 ? ` · ${summary.score}/${summary.max_score}` : ''
                      }`
                    : t('scorm.notAttempted')}
                  {summary?.lesson_location
                    ? ` · ${t('scorm.resumeAt', { location: summary.lesson_location })}`
                    : ''}
                </span>
              )}
            </div>
            {item.items && item.items.length > 0 && (
              <ScormToc
                items={item.items}
                activeItemId={activeItemId}
                attempt={attempt}
                onSelect={onSelect}
                depth={depth + 1}
              />
            )}
          </li>
        );
      })}
    </ul>
  );
}

export function ScormPage() {
  const { t } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [packages, setPackages] = useState<ScormPackage[] | null>(null);
  const [title, setTitle] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [active, setActive] = useState<ScormPackage | null>(null);
  const [activeItemId, setActiveItemId] = useState<string | null>(null);
  const [attempt, setAttempt] = useState<ScormAttempt | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const [courseData, packageData] = await Promise.all([api.getCourse(id), api.listScorm(id)]);
      setCourse(courseData);
      setPackages(packageData.packages);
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
      await api.uploadScorm(id, title, file);
      setTitle('');
      setFile(null);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const openPackage = async (pkg: ScormPackage) => {
    setActive(pkg);
    setActiveItemId(firstLaunchableItem(pkg.items)?.id ?? null);
    setAttempt(null);
    try {
      setAttempt(await api.getScormAttempt(pkg.id));
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    }
  };

  const refreshAttempt = async () => {
    if (!active) return;
    setBusy(true);
    setError(null);
    try {
      setAttempt(await api.getScormAttempt(active.id));
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const markCompleted = async () => {
    if (!active) return;
    setBusy(true);
    setError(null);
    try {
      const existingMax = attempt?.max_score ?? 0;
      await api.saveScormAttempt(active.id, {
        status: 'completed',
        score: attempt?.score ?? 0,
        max_score: existingMax,
      });
      setAttempt(await api.getScormAttempt(active.id));
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const removePackage = async (pkg: ScormPackage) => {
    if (!window.confirm(t('scorm.deleteConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteScorm(pkg.id);
      if (active?.id === pkg.id) setActive(null);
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
          <h1>{t('scorm.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {course.can_manage && (
        <section className="card stack">
          <h2>{t('scorm.upload')}</h2>
          <form className="form" onSubmit={upload}>
            <label className="field">
              <span>{t('scorm.titleLabel')}</span>
              <input
                maxLength={200}
                value={title}
                onChange={(event) => setTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('scorm.fileLabel')}</span>
              <input
                required
                type="file"
                accept=".zip,application/zip"
                onChange={(event) => setFile(event.target.files?.[0] ?? null)}
              />
            </label>
            <p className="hint">{t('scorm.hint')}</p>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy || !file}>
                {t('scorm.uploadSubmit')}
              </button>
            </div>
          </form>
        </section>
      )}

      <section className="stack">
        {packages !== null && packages.length === 0 && <p className="muted">{t('scorm.empty')}</p>}
        {(packages ?? []).map((pkg) => (
          <article key={pkg.id} className="card resource-item">
            <div className="assignment-head">
              <div>
                <strong>{pkg.title}</strong>
                <p className="metadata">
                  {pkg.version} · {Math.ceil(pkg.file_size / 1024)} KiB
                </p>
              </div>
              <div className="form-actions">
                <button
                  type="button"
                  className="btn btn-small btn-primary"
                  disabled={busy}
                  onClick={() => void openPackage(pkg)}
                >
                  {t('scorm.open')}
                </button>
                {pkg.can_manage && (
                  <button
                    type="button"
                    className="btn btn-small btn-danger"
                    disabled={busy}
                    onClick={() => void removePackage(pkg)}
                  >
                    {t('common.delete')}
                  </button>
                )}
              </div>
            </div>
          </article>
        ))}
      </section>

      {active && (
        <section className="card stack">
          <div className="assignment-head">
            <div>
              <h2>{active.title}</h2>
              {attempt && (
                <p className="metadata">
                  {t('scorm.status')}: {attempt.status}
                  {attempt.max_score > 0
                    ? ` · ${t('scorm.score', { score: attempt.score, max: attempt.max_score })}`
                    : ''}
                </p>
              )}
            </div>
            <div className="form-actions">
              <button
                type="button"
                className="btn btn-small btn-ghost"
                disabled={busy}
                onClick={() => void refreshAttempt()}
              >
                {t('scorm.refreshProgress')}
              </button>
              <button
                type="button"
                className="btn btn-small btn-ghost"
                disabled={busy}
                onClick={() => void markCompleted()}
              >
                {t('scorm.markCompleted')}
              </button>
              <button
                type="button"
                className="btn btn-small btn-ghost"
                onClick={() => {
                  setActive(null);
                  setActiveItemId(null);
                  setAttempt(null);
                }}
              >
                {t('common.cancel')}
              </button>
            </div>
          </div>
          {active.items && countLaunchableItems(active.items) > 1 && (
            <div className="stack">
              <h3>{t('scorm.contents')}</h3>
              <ScormToc
                items={active.items}
                activeItemId={activeItemId}
                attempt={attempt}
                onSelect={setActiveItemId}
              />
            </div>
          )}
          <iframe
            className="scorm-frame"
            title={active.title}
            src={api.scormLaunchUrl(active.id, activeItemId ?? undefined)}
          />
        </section>
      )}
    </div>
  );
}
