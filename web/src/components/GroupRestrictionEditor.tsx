import { useState } from 'react';
import { api, type CourseGroup } from '../api';
import { useI18n } from '../i18n';

interface GroupRestrictionEditorProps {
  courseId: string;
  contentType: 'assignment' | 'quiz' | 'forum';
  contentId: string;
}

export function GroupRestrictionEditor({
  courseId,
  contentType,
  contentId,
}: GroupRestrictionEditorProps) {
  const { t } = useI18n();
  const [loaded, setLoaded] = useState(false);
  const [groups, setGroups] = useState<CourseGroup[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const load = async () => {
    if (loaded) return;
    setError(null);
    try {
      const [groupData, restrictionData] = await Promise.all([
        api.listGroups(courseId),
        api.getGroupRestrictions(courseId, contentType, contentId),
      ]);
      setGroups(groupData.groups);
      setSelected(restrictionData.group_ids);
      setLoaded(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.error'));
    }
  };

  const toggle = (groupId: string, checked: boolean) => {
    setSaved(false);
    setSelected((current) =>
      checked
        ? current.includes(groupId)
          ? current
          : [...current, groupId]
        : current.filter((id) => id !== groupId),
    );
  };

  const save = async () => {
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      const result = await api.setGroupRestrictions(courseId, contentType, contentId, selected);
      setSelected(result.group_ids);
      setSaved(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.error'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <details
      className="group-restrictions"
      onToggle={(event) => {
        if ((event.target as HTMLDetailsElement).open) void load();
      }}
    >
      <summary>{t('groupRestrictions.title')}</summary>
      <div className="stack">
        <p className="hint">{t('groupRestrictions.hint')}</p>
        {loaded && groups.length === 0 && (
          <p className="muted">{t('groupRestrictions.noGroups')}</p>
        )}
        {loaded &&
          groups.map((group) => (
            <label key={group.id} className="checkbox-field">
              <input
                type="checkbox"
                checked={selected.includes(group.id)}
                onChange={(event) => toggle(group.id, event.target.checked)}
              />
              <span>
                {group.name} ({group.member_count})
              </span>
            </label>
          ))}
        {error && <p className="alert alert-error">{error}</p>}
        {loaded && groups.length > 0 && (
          <div className="form-actions">
            <button
              type="button"
              className="btn btn-small btn-primary"
              disabled={busy}
              onClick={() => void save()}
            >
              {t('groupRestrictions.save')}
            </button>
            {saved && <span className="muted">{t('groupRestrictions.saved')}</span>}
          </div>
        )}
      </div>
    </details>
  );
}
