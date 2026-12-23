import { type FormEvent, useEffect, useState } from 'react';
import { ApiError, api, type PluginSettings } from '../api';
import { useI18n } from '../i18n';
import { ErrorMessage } from './ErrorMessage';

interface PluginSettingsFormProps {
  settings: PluginSettings;
  onSaved: (settings: PluginSettings) => void;
}

export function PluginSettingsForm({ settings, onSaved }: PluginSettingsFormProps) {
  const { t } = useI18n();
  const [textValues, setTextValues] = useState<Record<string, string>>({});
  const [boolValues, setBoolValues] = useState<Record<string, boolean>>({});
  const [secretValues, setSecretValues] = useState<Record<string, string>>({});
  const [clearSecrets, setClearSecrets] = useState<Record<string, boolean>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  useEffect(() => {
    const nextText: Record<string, string> = {};
    const nextBool: Record<string, boolean> = {};
    for (const setting of settings.schema) {
      const value = settings.values[setting.key];
      if (setting.type === 'boolean') {
        nextBool[setting.key] = Boolean(value);
      } else if (setting.type === 'number') {
        nextText[setting.key] = value === undefined || value === null ? '' : String(value);
      } else if (setting.type !== 'secret') {
        nextText[setting.key] = value === undefined || value === null ? '' : String(value);
      }
    }
    setTextValues(nextText);
    setBoolValues(nextBool);
    setSecretValues({});
    setClearSecrets({});
    setError(null);
  }, [settings]);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const values: Record<string, unknown> = {};
    for (const setting of settings.schema) {
      switch (setting.type) {
        case 'boolean':
          values[setting.key] = Boolean(boolValues[setting.key]);
          break;
        case 'number': {
          const raw = (textValues[setting.key] ?? '').trim();
          if (raw === '') break;
          const parsed = Number(raw);
          if (!Number.isFinite(parsed)) {
            setError(
              new ApiError(0, 'validation_error', t('admin.pluginNumberInvalid'), {
                [setting.key]: t('admin.pluginNumberInvalid'),
              }),
            );
            return;
          }
          values[setting.key] = parsed;
          break;
        }
        case 'secret':
          if (clearSecrets[setting.key]) {
            values[setting.key] = '';
          } else if ((secretValues[setting.key] ?? '') !== '') {
            values[setting.key] = secretValues[setting.key];
          }
          break;
        default:
          values[setting.key] = textValues[setting.key] ?? '';
      }
    }
    setBusy(true);
    setError(null);
    try {
      const updated = await api.updatePluginSettings(settings.plugin_id, values);
      onSaved(updated);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="stack plugin-settings" onSubmit={submit}>
      <ErrorMessage error={error} />
      {settings.schema.map((setting) => {
        const id = `plugin-${settings.plugin_id}-${setting.key}`;
        const secretSet = Boolean(settings.secrets_set?.[setting.key]);
        if (setting.type === 'boolean') {
          return (
            <label key={setting.key} className="checkbox-field" htmlFor={id}>
              <input
                id={id}
                type="checkbox"
                checked={Boolean(boolValues[setting.key])}
                onChange={(event) =>
                  setBoolValues((current) => ({
                    ...current,
                    [setting.key]: event.target.checked,
                  }))
                }
              />
              <span>
                {setting.label}
                {setting.required ? ' *' : ''}
              </span>
              {setting.description && <small className="muted">{setting.description}</small>}
            </label>
          );
        }
        if (setting.type === 'select') {
          return (
            <label key={setting.key} className="field" htmlFor={id}>
              <span>
                {setting.label}
                {setting.required ? ' *' : ''}
              </span>
              <select
                id={id}
                value={textValues[setting.key] ?? ''}
                onChange={(event) =>
                  setTextValues((current) => ({
                    ...current,
                    [setting.key]: event.target.value,
                  }))
                }
              >
                {(setting.options ?? []).map((option) => (
                  <option key={option.value} value={option.value}>
                    {option.label}
                  </option>
                ))}
              </select>
              {setting.description && <small className="muted">{setting.description}</small>}
            </label>
          );
        }
        if (setting.type === 'secret') {
          return (
            <div key={setting.key} className="field">
              <label htmlFor={id}>
                <span>
                  {setting.label}
                  {setting.required ? ' *' : ''}
                </span>
                <input
                  id={id}
                  type="password"
                  autoComplete="new-password"
                  maxLength={setting.max_length}
                  placeholder={secretSet ? t('admin.pluginSecretSet') : ''}
                  value={secretValues[setting.key] ?? ''}
                  onChange={(event) =>
                    setSecretValues((current) => ({
                      ...current,
                      [setting.key]: event.target.value,
                    }))
                  }
                />
              </label>
              {secretSet && (
                <label className="checkbox-field" htmlFor={`${id}-clear`}>
                  <input
                    id={`${id}-clear`}
                    type="checkbox"
                    checked={Boolean(clearSecrets[setting.key])}
                    onChange={(event) =>
                      setClearSecrets((current) => ({
                        ...current,
                        [setting.key]: event.target.checked,
                      }))
                    }
                  />
                  <span>{t('admin.pluginSecretClear')}</span>
                </label>
              )}
              {setting.description && <small className="muted">{setting.description}</small>}
            </div>
          );
        }
        return (
          <label key={setting.key} className="field" htmlFor={id}>
            <span>
              {setting.label}
              {setting.required ? ' *' : ''}
            </span>
            <input
              id={id}
              type={setting.type === 'number' ? 'number' : 'text'}
              step={setting.type === 'number' ? 'any' : undefined}
              maxLength={setting.max_length}
              value={textValues[setting.key] ?? ''}
              onChange={(event) =>
                setTextValues((current) => ({
                  ...current,
                  [setting.key]: event.target.value,
                }))
              }
            />
            {setting.description && <small className="muted">{setting.description}</small>}
          </label>
        );
      })}
      <div className="form-actions">
        <button className="btn btn-primary" type="submit" disabled={busy}>
          {busy ? t('common.loading') : t('admin.pluginSaveSettings')}
        </button>
      </div>
    </form>
  );
}
