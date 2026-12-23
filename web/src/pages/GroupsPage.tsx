import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { type ApiError, api, type CourseDetail, type CourseGroup } from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { useI18n } from '../i18n';

export function GroupsPage() {
  const { t } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [groups, setGroups] = useState<CourseGroup[] | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [editingId, setEditingId] = useState<string | null>(null);
  const [draftMembers, setDraftMembers] = useState<string[]>([]);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const courseData = await api.getCourse(id);
      const groupData = await api.listGroups(id);
      setCourse(courseData);
      setGroups(groupData.groups);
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

  const createGroup = async (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    setBusy(true);
    setError(null);
    try {
      await api.createGroup(id, { name, description });
      setName('');
      setDescription('');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const removeGroup = async (groupId: string) => {
    if (!window.confirm(t('groups.deleteConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteGroup(groupId);
      if (editingId === groupId) setEditingId(null);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const toggleMember = (userId: string, checked: boolean) => {
    setDraftMembers((current) =>
      checked
        ? current.includes(userId)
          ? current
          : [...current, userId]
        : current.filter((id) => id !== userId),
    );
  };

  const saveMembers = async (groupId: string) => {
    setBusy(true);
    setError(null);
    try {
      await api.setGroupMembers(groupId, draftMembers);
      setEditingId(null);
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

  const enrolled = course.enrolments ?? [];
  const userById = new Map(enrolled.map((enr) => [enr.user_id, enr]));

  return (
    <div className="stack-lg">
      <Link to={`/courses/${id}`} className="back-link">
        ← {t('course.back')}
      </Link>
      <div className="page-header">
        <div>
          <h1>{t('groups.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {!course.can_manage ? (
        <p className="muted">{t('errors.forbidden')}</p>
      ) : (
        <>
          <section className="card" aria-labelledby="groups-add-heading">
            <h2 id="groups-add-heading">{t('groups.add')}</h2>
            <form className="form form-inline" onSubmit={createGroup}>
              <label className="field">
                <span>{t('groups.nameLabel')}</span>
                <input
                  required
                  maxLength={150}
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                />
              </label>
              <label className="field">
                <span>{t('groups.descriptionLabel')}</span>
                <input
                  maxLength={1000}
                  value={description}
                  onChange={(event) => setDescription(event.target.value)}
                />
              </label>
              <div className="form-actions">
                <button type="submit" className="btn btn-primary" disabled={busy}>
                  {t('groups.create')}
                </button>
              </div>
            </form>
          </section>

          <section className="stack" aria-labelledby="groups-list-heading">
            <h2 id="groups-list-heading">{t('groups.open')}</h2>
            {groups !== null && groups.length === 0 && <p className="muted">{t('groups.empty')}</p>}
            {(groups ?? []).map((group) => (
              <article key={group.id} className="card stack">
                <div className="assignment-head">
                  <div>
                    <h3>{group.name}</h3>
                    {group.description && <p className="muted">{group.description}</p>}
                    <p className="metadata">
                      {t('groups.members')}: {group.member_count}
                    </p>
                  </div>
                  <div className="form-actions">
                    <button
                      type="button"
                      className="btn btn-small btn-ghost"
                      disabled={busy}
                      onClick={() => {
                        setEditingId(editingId === group.id ? null : group.id);
                        setDraftMembers(group.member_ids ?? []);
                      }}
                    >
                      {t('groups.editMembers')}
                    </button>
                    <button
                      type="button"
                      className="btn btn-small btn-danger"
                      disabled={busy}
                      onClick={() => void removeGroup(group.id)}
                    >
                      {t('groups.delete')}
                    </button>
                  </div>
                </div>
                {editingId !== group.id ? (
                  group.member_ids.length === 0 ? (
                    <p className="muted">{t('groups.noMembers')}</p>
                  ) : (
                    <ul className="file-list">
                      {group.member_ids.map((userId) => {
                        const member = userById.get(userId);
                        return (
                          <li key={userId} className="file-item">
                            {member ? `${member.display_name} (${member.email})` : userId}
                          </li>
                        );
                      })}
                    </ul>
                  )
                ) : (
                  <div className="stack">
                    {enrolled.length === 0 && <p className="muted">{t('groups.noMembers')}</p>}
                    {enrolled.map((member) => (
                      <label key={member.user_id} className="checkbox-field">
                        <input
                          type="checkbox"
                          checked={draftMembers.includes(member.user_id)}
                          onChange={(event) => toggleMember(member.user_id, event.target.checked)}
                        />
                        <span>
                          {member.display_name} ({member.email})
                        </span>
                      </label>
                    ))}
                    <div className="form-actions">
                      <button
                        type="button"
                        className="btn btn-primary"
                        disabled={busy}
                        onClick={() => void saveMembers(group.id)}
                      >
                        {t('groups.saveMembers')}
                      </button>
                    </div>
                  </div>
                )}
              </article>
            ))}
          </section>
        </>
      )}
    </div>
  );
}
