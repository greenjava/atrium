import { type FormEvent, useEffect, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { type ApiError, api, type SearchResult } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function SearchPage() {
  const { t } = useI18n();
  const [searchParams, setSearchParams] = useSearchParams();
  const query = (searchParams.get('q') ?? '').trim();
  const [draft, setDraft] = useState(query);
  const [results, setResults] = useState<SearchResult[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  useEffect(() => {
    setDraft(query);
  }, [query]);

  useEffect(() => {
    let active = true;
    if (Array.from(query).length < 2) {
      setResults(null);
      setError(null);
      setLoading(false);
      return () => {
        active = false;
      };
    }
    setLoading(true);
    setError(null);
    api
      .search(query, 50)
      .then((data) => {
        if (!active) return;
        setResults(data.results);
      })
      .catch((err) => {
        if (!active) return;
        setResults(null);
        setError(err instanceof Error ? err : new Error(t('common.error')));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [query, t]);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const trimmed = draft.trim();
    if (trimmed) {
      setSearchParams({ q: trimmed });
    } else {
      setSearchParams({});
    }
  };

  const typeLabel = (type: string) => t(`search.types.${type}`, undefined, type);

  return (
    <div className="stack-lg">
      <div className="page-header">
        <div>
          <h1>{t('search.title')}</h1>
          <p className="muted">{t('search.subtitle')}</p>
        </div>
      </div>

      <form className="search-form" onSubmit={submit}>
        <input
          type="search"
          value={draft}
          onChange={(event) => setDraft(event.target.value)}
          placeholder={t('search.placeholder')}
          aria-label={t('search.title')}
          maxLength={100}
        />
        <button type="submit" className="btn btn-primary">
          {t('search.submit')}
        </button>
      </form>

      <ErrorMessage error={error} />
      {query.length > 0 && Array.from(query).length < 2 && (
        <p className="muted">{t('search.hint')}</p>
      )}
      {loading && <p className="muted">{t('common.loading')}</p>}
      {!loading && results !== null && (
        <section className="stack" aria-live="polite">
          <p className="metadata">{t('search.resultsCount', { count: results.length })}</p>
          {results.length === 0 && (
            <div className="empty-state">{t('search.empty', { query })}</div>
          )}
          {results.map((result) => (
            <article key={`${result.type}:${result.id}`} className="card search-result">
              <div className="search-result-head">
                <span className="badge">{typeLabel(result.type)}</span>
                {result.course_title && (
                  <span className="metadata">
                    {t('search.courseIn', { course: result.course_title })}
                  </span>
                )}
              </div>
              <Link to={result.url} className="search-result-title">
                {result.title}
              </Link>
              {result.snippet && <p className="muted search-snippet">{result.snippet}</p>}
            </article>
          ))}
        </section>
      )}
    </div>
  );
}
