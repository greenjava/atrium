import { ApiError } from '../api';
import { useI18n } from '../i18n';

export function ErrorMessage({ error }: { error: ApiError | Error | null }) {
  const { t } = useI18n();
  if (!error) return null;
  if (error instanceof ApiError) {
    const key = `errors.${error.code.replaceAll('.', '_')}`;
    const message = t(key, undefined, error.message);
    const fields = error.fields ? Object.entries(error.fields) : [];
    return (
      <div className="alert alert-error" role="alert">
        <p>{message}</p>
        {fields.length > 0 && (
          <ul className="error-fields">
            {fields.map(([field, detail]) => (
              <li key={field}>
                <strong>{field}</strong>: {detail}
              </li>
            ))}
          </ul>
        )}
      </div>
    );
  }
  return (
    <div className="alert alert-error" role="alert">
      {error.message || t('common.error')}
    </div>
  );
}
