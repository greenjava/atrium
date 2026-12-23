import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { type ApiError, api, type CourseDetail, type Gradebook, type GradeCategory } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function GradebookPage() {
  const { t } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [book, setBook] = useState<Gradebook | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [title, setTitle] = useState('');
  const [maxScore, setMaxScore] = useState('20');
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [categoryTitle, setCategoryTitle] = useState('');
  const [categoryWeight, setCategoryWeight] = useState('20');
  const [categoryDrafts, setCategoryDrafts] = useState<Record<string, string[]>>({});

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const [courseData, bookData] = await Promise.all([api.getCourse(id), api.getGradebook(id)]);
      setCourse(courseData);
      setBook(bookData);
      setDrafts({});
      setCategoryDrafts(
        Object.fromEntries(
          bookData.categories.map((category) => [category.id, category.item_keys]),
        ),
      );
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

  const createItem = async (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    setBusy(true);
    setError(null);
    try {
      await api.createGradeItem(id, { title, max_score: Number(maxScore) });
      setTitle('');
      setMaxScore('20');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const removeItem = async (manualId: string) => {
    if (!window.confirm(t('gradebook.deleteItemConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteGradeItem(manualId);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const saveGrade = async (
    manualId: string,
    userId: string,
    itemKey: string,
    current: number | undefined,
    raw: string,
  ) => {
    const value = raw.trim();
    if (value === '') {
      if (current === undefined) return;
      setDrafts((prev) => ({ ...prev, [`${itemKey}:${userId}`]: String(current) }));
      return;
    }
    const grade = Number(value);
    if (Number.isInteger(grade) && grade === current) return;
    setBusy(true);
    setError(null);
    try {
      const feedback = book?.rows.find((row) => row.user_id === userId)?.feedbacks?.[itemKey] ?? '';
      await api.setManualGrade(manualId, userId, { grade, feedback });
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
      await load();
    } finally {
      setBusy(false);
    }
  };

  const createCategory = async (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    setBusy(true);
    setError(null);
    try {
      await api.createGradeCategory(id, {
        title: categoryTitle,
        weight: Number(categoryWeight),
      });
      setCategoryTitle('');
      setCategoryWeight('20');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const deleteCategory = async (categoryId: string) => {
    if (!window.confirm(t('gradebook.deleteCategoryConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteGradeCategory(categoryId);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const toggleCategoryItem = (categoryId: string, itemKey: string, checked: boolean) => {
    setCategoryDrafts((current) => {
      const keys = current[categoryId] ?? [];
      return {
        ...current,
        [categoryId]: checked
          ? keys.includes(itemKey)
            ? keys
            : [...keys, itemKey]
          : keys.filter((key) => key !== itemKey),
      };
    });
  };

  const saveCategoryItems = async (category: GradeCategory) => {
    setBusy(true);
    setError(null);
    try {
      await api.setGradeCategoryItems(category.id, categoryDrafts[category.id] ?? []);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const itemTypeLabel = (type: string) => {
    if (type === 'manual') return t('gradebook.manual');
    if (type === 'assignment') return t('gradebook.assignment');
    return t('gradebook.quiz');
  };

  if (loading) {
    return <p className="muted">{t('common.loading')}</p>;
  }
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

  const studentRow = book?.rows[0];

  return (
    <div className="stack-lg">
      <Link to={`/courses/${id}`} className="back-link">
        ← {t('course.back')}
      </Link>
      <div className="page-header">
        <div>
          <h1>{t('gradebook.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {book?.can_manage && (
        <section className="card" aria-labelledby="gradebook-add-heading">
          <h2 id="gradebook-add-heading">{t('gradebook.addItem')}</h2>
          <form className="form form-inline" onSubmit={createItem}>
            <label className="field">
              <span>{t('gradebook.titleLabel')}</span>
              <input
                required
                maxLength={200}
                value={title}
                onChange={(event) => setTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('gradebook.maxScoreLabel')}</span>
              <input
                required
                type="number"
                min={1}
                max={1000}
                step={1}
                value={maxScore}
                onChange={(event) => setMaxScore(event.target.value)}
              />
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('gradebook.createItem')}
              </button>
            </div>
          </form>
        </section>
      )}

      {book?.can_manage && (
        <section className="card stack" aria-labelledby="gradebook-categories-heading">
          <h2 id="gradebook-categories-heading">{t('gradebook.categories')}</h2>
          <p className="hint">{t('gradebook.categoriesHint')}</p>
          {(book.categories ?? []).length === 0 && (
            <p className="muted">{t('gradebook.noCategories')}</p>
          )}
          {(book.categories ?? []).map((category) => (
            <article key={category.id} className="resource-item stack">
              <div className="assignment-head">
                <div>
                  <strong>{category.title}</strong>{' '}
                  <span className="badge">{category.weight}%</span>
                </div>
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  disabled={busy}
                  onClick={() => void deleteCategory(category.id)}
                >
                  {t('common.delete')}
                </button>
              </div>
              <div className="stack">
                {book.items.map((item) => {
                  const keys = categoryDrafts[category.id] ?? [];
                  return (
                    <label key={item.key} className="checkbox-field">
                      <input
                        type="checkbox"
                        checked={keys.includes(item.key)}
                        onChange={(event) =>
                          toggleCategoryItem(category.id, item.key, event.target.checked)
                        }
                      />
                      <span>
                        {item.title} ({itemTypeLabel(item.type)} · {item.max_score})
                      </span>
                    </label>
                  );
                })}
              </div>
              <div className="form-actions">
                <button
                  type="button"
                  className="btn btn-small btn-primary"
                  disabled={busy}
                  onClick={() => void saveCategoryItems(category)}
                >
                  {t('gradebook.saveCategoryItems')}
                </button>
              </div>
            </article>
          ))}
          <form className="form form-inline" onSubmit={createCategory}>
            <label className="field">
              <span>{t('gradebook.categoryTitle')}</span>
              <input
                required
                maxLength={200}
                value={categoryTitle}
                onChange={(event) => setCategoryTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('gradebook.categoryWeight')}</span>
              <input
                required
                type="number"
                min={1}
                max={100}
                step={1}
                value={categoryWeight}
                onChange={(event) => setCategoryWeight(event.target.value)}
              />
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('gradebook.addCategory')}
              </button>
            </div>
          </form>
        </section>
      )}

      {book && book.items.length === 0 && <p className="muted">{t('gradebook.noItems')}</p>}

      {book?.can_manage && book.items.length > 0 && (
        <section className="card">
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('gradebook.student')}</th>
                  {book.items.map((item) => (
                    <th key={item.key}>
                      <div>{item.title}</div>
                      <span className="muted">
                        {itemTypeLabel(item.type)} · {item.max_score}
                      </span>
                      {item.editable && item.manual_id && (
                        <div>
                          <button
                            type="button"
                            className="btn btn-small btn-ghost"
                            disabled={busy}
                            onClick={() => void removeItem(item.manual_id as string)}
                          >
                            {t('gradebook.deleteItem')}
                          </button>
                        </div>
                      )}
                    </th>
                  ))}
                  <th>{t('gradebook.total')}</th>
                </tr>
              </thead>
              <tbody>
                {book.rows.map((row) => (
                  <tr key={row.user_id}>
                    <td>
                      <strong>{row.display_name || row.user_id}</strong>
                      <div className="muted">{row.email}</div>
                    </td>
                    {book.items.map((item) => {
                      const score = row.scores[item.key];
                      if (item.editable && item.manual_id) {
                        const draftKey = `${item.key}:${row.user_id}`;
                        const value =
                          drafts[draftKey] ?? (score === undefined ? '' : String(score));
                        return (
                          <td key={item.key}>
                            <input
                              className="gradebook-input"
                              type="number"
                              min={0}
                              max={item.max_score}
                              step={1}
                              disabled={busy}
                              value={value}
                              onChange={(event) =>
                                setDrafts((prev) => ({ ...prev, [draftKey]: event.target.value }))
                              }
                              onBlur={(event) =>
                                void saveGrade(
                                  item.manual_id as string,
                                  row.user_id,
                                  item.key,
                                  score,
                                  event.target.value,
                                )
                              }
                            />
                          </td>
                        );
                      }
                      return <td key={item.key}>{score === undefined ? '—' : score}</td>;
                    })}
                    <td>
                      {book.weighted ? (
                        <>
                          <strong>
                            {t('gradebook.weightedPercentage', { percentage: row.percentage })}
                          </strong>
                          <div className="muted">
                            {row.total_max > 0
                              ? t('gradebook.outOf', {
                                  score: row.total_earned,
                                  max: row.total_max,
                                })
                              : '—'}
                          </div>
                        </>
                      ) : row.total_max > 0 ? (
                        t('gradebook.outOf', { score: row.total_earned, max: row.total_max })
                      ) : (
                        '—'
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      {book && !book.can_manage && (
        <section className="card">
          {book.items.length === 0 ? (
            <p className="muted">{t('gradebook.noItems')}</p>
          ) : (
            <div className="table-wrap">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>{t('gradebook.titleLabel')}</th>
                    <th>{t('gradebook.score')}</th>
                    <th>{t('gradebook.feedback')}</th>
                  </tr>
                </thead>
                <tbody>
                  {book.items.map((item) => {
                    const score = studentRow?.scores[item.key];
                    return (
                      <tr key={item.key}>
                        <td>
                          <strong>{item.title}</strong>
                          <div className="muted">{itemTypeLabel(item.type)}</div>
                        </td>
                        <td>
                          {score === undefined
                            ? '—'
                            : t('gradebook.outOf', { score, max: item.max_score })}
                        </td>
                        <td>{studentRow?.feedbacks?.[item.key] ?? ''}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
          {studentRow && book.weighted ? (
            <p>
              <strong>{t('gradebook.total')}: </strong>
              {t('gradebook.weightedPercentage', { percentage: studentRow.percentage })}{' '}
              {studentRow.total_max > 0 && (
                <span className="muted">
                  (
                  {t('gradebook.outOf', {
                    score: studentRow.total_earned,
                    max: studentRow.total_max,
                  })}
                  )
                </span>
              )}
            </p>
          ) : studentRow && studentRow.total_max > 0 ? (
            <p>
              <strong>{t('gradebook.total')}: </strong>
              {t('gradebook.outOf', {
                score: studentRow.total_earned,
                max: studentRow.total_max,
              })}
            </p>
          ) : (
            <p className="muted">{t('gradebook.noGrades')}</p>
          )}
        </section>
      )}
    </div>
  );
}
