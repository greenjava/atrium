import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import {
  type ApiError,
  api,
  type CourseDetail,
  type DiscussionDetail,
  type Forum,
  type ForumDetail,
} from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { GroupRestrictionEditor } from '../components/GroupRestrictionEditor';
import { useI18n } from '../i18n';

export function ForumsPage() {
  const { t } = useI18n();
  const { id } = useParams<{ id: string }>();
  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [forums, setForums] = useState<Forum[] | null>(null);
  const [activeForum, setActiveForum] = useState<ForumDetail | null>(null);
  const [activeDiscussion, setActiveDiscussion] = useState<DiscussionDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [forumTitle, setForumTitle] = useState('');
  const [forumDescription, setForumDescription] = useState('');
  const [discTitle, setDiscTitle] = useState('');
  const [discBody, setDiscBody] = useState('');
  const [replyBody, setReplyBody] = useState('');

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const [courseData, forumData] = await Promise.all([api.getCourse(id), api.listForums(id)]);
      setCourse(courseData);
      setForums(forumData.forums);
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

  const run = async (action: () => Promise<unknown>, onSuccess?: () => void) => {
    setBusy(true);
    setError(null);
    try {
      await action();
      onSuccess?.();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const createForum = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    void run(
      () => api.createForum(id, { title: forumTitle, description: forumDescription }),
      () => {
        setForumTitle('');
        setForumDescription('');
        void load();
      },
    );
  };

  const openForum = async (forumId: string) => {
    setBusy(true);
    setError(null);
    try {
      const detail = await api.getForum(forumId);
      setActiveForum(detail);
      setActiveDiscussion(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const openDiscussion = async (discussionId: string) => {
    setBusy(true);
    setError(null);
    try {
      const detail = await api.getDiscussion(discussionId);
      setActiveDiscussion(detail);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const createDiscussion = (event: FormEvent) => {
    event.preventDefault();
    if (!activeForum) return;
    void run(
      () => api.createDiscussion(activeForum.id, { title: discTitle, body: discBody }),
      () => {
        setDiscTitle('');
        setDiscBody('');
        void openForum(activeForum.id);
      },
    );
  };

  const createReply = (event: FormEvent) => {
    event.preventDefault();
    if (!activeDiscussion) return;
    void run(
      () => api.createPost(activeDiscussion.id, { body: replyBody }),
      () => {
        setReplyBody('');
        void openDiscussion(activeDiscussion.id);
        if (activeForum) void openForum(activeForum.id);
      },
    );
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
          <h1>{t('forums.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {activeDiscussion ? (
        <section className="card stack">
          <button
            type="button"
            className="btn btn-small btn-ghost back-link"
            onClick={() => setActiveDiscussion(null)}
          >
            ← {activeForum?.title ?? t('forums.title')}
          </button>
          <h2>{activeDiscussion.title}</h2>
          <p className="metadata">
            {activeDiscussion.author_name || activeDiscussion.author_id} · {activeDiscussion.body}
          </p>
          <h3>{t('forums.reply')}</h3>
          {activeDiscussion.posts.length === 0 && <p className="muted">{t('forums.noPosts')}</p>}
          {activeDiscussion.posts.map((post) => (
            <article key={post.id} className="resource-item">
              <div className="assignment-head">
                <div>
                  <strong>{post.author_name || post.author_id}</strong>
                  <p className="resource-content">{post.body}</p>
                </div>
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  disabled={busy}
                  onClick={() =>
                    void run(
                      () => api.deletePost(post.id),
                      () => {
                        void openDiscussion(activeDiscussion.id);
                        if (activeForum) void openForum(activeForum.id);
                      },
                    )
                  }
                >
                  {t('forums.deletePost')}
                </button>
              </div>
            </article>
          ))}
          <form className="form" onSubmit={createReply}>
            <label className="field">
              <span>{t('forums.message')}</span>
              <textarea
                required
                rows={3}
                maxLength={20000}
                value={replyBody}
                onChange={(event) => setReplyBody(event.target.value)}
              />
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('forums.sendReply')}
              </button>
            </div>
          </form>
          <button
            type="button"
            className="btn btn-small btn-danger"
            disabled={busy}
            onClick={() =>
              void run(
                () => api.deleteDiscussion(activeDiscussion.id),
                () => {
                  setActiveDiscussion(null);
                  if (activeForum) void openForum(activeForum.id);
                },
              )
            }
          >
            {t('forums.deleteDiscussion')}
          </button>
        </section>
      ) : activeForum ? (
        <section className="card stack">
          <button
            type="button"
            className="btn btn-small btn-ghost back-link"
            onClick={() => setActiveForum(null)}
          >
            ← {t('forums.title')}
          </button>
          <h2>{activeForum.title}</h2>
          {activeForum.description && <p className="muted">{activeForum.description}</p>}
          <h3>{t('forums.discussions')}</h3>
          {activeForum.discussions.length === 0 && (
            <p className="muted">{t('forums.noDiscussions')}</p>
          )}
          {activeForum.discussions.map((discussion) => (
            <article key={discussion.id} className="resource-item">
              <button
                type="button"
                className="link-button"
                onClick={() => void openDiscussion(discussion.id)}
              >
                {discussion.title}
              </button>
              <p className="metadata">
                {discussion.author_name || discussion.author_id} · {discussion.post_count}{' '}
                {t('forums.reply')}
              </p>
            </article>
          ))}
          {activeForum.can_manage && (
            <button
              type="button"
              className="btn btn-small btn-danger"
              disabled={busy}
              onClick={() => {
                if (!window.confirm(t('forums.deleteConfirm'))) return;
                void run(
                  () => api.deleteForum(activeForum.id),
                  () => {
                    setActiveForum(null);
                    void load();
                  },
                );
              }}
            >
              {t('forums.delete')}
            </button>
          )}
          <form className="form" onSubmit={createDiscussion}>
            <h3>{t('forums.newDiscussion')}</h3>
            <label className="field">
              <span>{t('forums.discussionTitle')}</span>
              <input
                required
                maxLength={200}
                value={discTitle}
                onChange={(event) => setDiscTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('forums.message')}</span>
              <textarea
                required
                rows={3}
                maxLength={20000}
                value={discBody}
                onChange={(event) => setDiscBody(event.target.value)}
              />
            </label>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('forums.postDiscussion')}
              </button>
            </div>
          </form>
        </section>
      ) : (
        <>
          {course.can_manage && (
            <section className="card">
              <h2>{t('forums.add')}</h2>
              <form className="form form-inline" onSubmit={createForum}>
                <label className="field">
                  <span>{t('forums.titleLabel')}</span>
                  <input
                    required
                    maxLength={200}
                    value={forumTitle}
                    onChange={(event) => setForumTitle(event.target.value)}
                  />
                </label>
                <label className="field">
                  <span>{t('forums.descriptionLabel')}</span>
                  <input
                    maxLength={5000}
                    value={forumDescription}
                    onChange={(event) => setForumDescription(event.target.value)}
                  />
                </label>
                <div className="form-actions">
                  <button type="submit" className="btn btn-primary" disabled={busy}>
                    {t('forums.create')}
                  </button>
                </div>
              </form>
            </section>
          )}
          <section className="stack">
            {forums !== null && forums.length === 0 && <p className="muted">{t('forums.empty')}</p>}
            {(forums ?? []).map((forum) => (
              <article key={forum.id} className="card resource-item">
                <div className="assignment-head">
                  <div>
                    <button
                      type="button"
                      className="link-button"
                      onClick={() => void openForum(forum.id)}
                    >
                      {forum.title}
                    </button>
                    {forum.description && <p className="muted">{forum.description}</p>}
                    <p className="metadata">
                      {t('forums.discussions')}: {forum.discussion_count}
                    </p>
                  </div>
                </div>
                {forum.can_manage && (
                  <GroupRestrictionEditor
                    courseId={forum.course_id}
                    contentType="forum"
                    contentId={forum.id}
                  />
                )}
              </article>
            ))}
          </section>
        </>
      )}
    </div>
  );
}
