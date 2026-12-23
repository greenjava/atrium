import { type FormEvent, useState } from 'react';
import { type ApiError, type Assignment, type AssignmentDetail, api } from '../api';
import { useI18n } from '../i18n';
import { ErrorMessage } from './ErrorMessage';
import { Markdown } from './Markdown';

interface AssignmentCardProps {
  assignment: Assignment;
  canSubmit: boolean;
  onChanged: () => Promise<void>;
  formatDate: (iso: string) => string;
}

export function AssignmentCard({
  assignment,
  canSubmit,
  onChanged,
  formatDate,
}: AssignmentCardProps) {
  const { t } = useI18n();
  const [content, setContent] = useState(assignment.my_submission?.content ?? '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [detail, setDetail] = useState<AssignmentDetail | null>(null);
  const [showSubmissions, setShowSubmissions] = useState(false);
  const [drafts, setDrafts] = useState<Record<string, { grade: string; feedback: string }>>({});

  const submitAnswer = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.submitAssignment(assignment.id, { content });
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const loadDetail = async (): Promise<void> => {
    setBusy(true);
    setError(null);
    try {
      const data = await api.getAssignment(assignment.id);
      setDetail(data);
      const nextDrafts: Record<string, { grade: string; feedback: string }> = {};
      for (const sub of data.submissions ?? []) {
        nextDrafts[sub.user_id] = {
          grade: sub.grade === null ? '' : String(sub.grade),
          feedback: sub.feedback,
        };
      }
      setDrafts(nextDrafts);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const toggleSubmissions = async () => {
    if (showSubmissions) {
      setShowSubmissions(false);
      return;
    }
    await loadDetail();
    setShowSubmissions(true);
  };

  const saveGrade = async (userId: string) => {
    const draft = drafts[userId] ?? { grade: '', feedback: '' };
    setBusy(true);
    setError(null);
    try {
      await api.gradeSubmission(assignment.id, userId, {
        grade: Number(draft.grade),
        feedback: draft.feedback,
      });
      await onChanged();
      await loadDetail();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const remove = async () => {
    if (!window.confirm(t('assignments.deleteConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteAssignment(assignment.id);
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const submission = assignment.my_submission;

  return (
    <article className="card assignment-card">
      <div className="assignment-head">
        <div>
          <h3>{assignment.title}</h3>
          <p className="metadata">
            {assignment.due_at
              ? t('assignments.due', { date: formatDate(assignment.due_at) })
              : t('assignments.noDue')}{' '}
            · {t('assignments.maxScore', { score: assignment.max_score })}
          </p>
        </div>
        {assignment.can_manage && (
          <button
            type="button"
            className="btn btn-small btn-danger"
            onClick={remove}
            disabled={busy}
          >
            {t('assignments.delete')}
          </button>
        )}
      </div>
      {assignment.description && <Markdown>{assignment.description}</Markdown>}
      <ErrorMessage error={error} />

      {submission && (
        <div className="submission-summary">
          <span className="badge">
            {submission.grade === null
              ? t('assignments.notGraded')
              : t('assignments.graded', { grade: submission.grade, max: assignment.max_score })}
          </span>
          <span className="muted">
            {t('assignments.submittedAt', { date: formatDate(submission.submitted_at) })}
          </span>
          {submission.feedback && (
            <p className="resource-content">
              <strong>{t('assignments.feedback')}:</strong> {submission.feedback}
            </p>
          )}
        </div>
      )}

      {canSubmit && (
        <form className="form submission-box" onSubmit={submitAnswer}>
          <label className="field">
            <span>
              {submission ? t('assignments.yourSubmission') : t('assignments.submissionLabel')}
            </span>
            <textarea
              required
              rows={3}
              maxLength={50000}
              value={content}
              onChange={(event) => setContent(event.target.value)}
            />
          </label>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {submission ? t('assignments.resubmit') : t('assignments.submitSubmission')}
            </button>
          </div>
        </form>
      )}

      {assignment.can_manage && (
        <div className="assignment-management">
          <div className="assignment-stats">
            <span className="badge">
              {t('assignments.submissions')}: {assignment.submission_count}
            </span>
            <span className="badge badge-accent">
              {t('assignments.grade')}: {assignment.graded_count}/{assignment.submission_count}
            </span>
          </div>
          <button
            type="button"
            className="btn btn-small btn-ghost"
            onClick={toggleSubmissions}
            disabled={busy}
          >
            {showSubmissions
              ? t('assignments.hideSubmissions')
              : t('assignments.viewSubmissions', { count: assignment.submission_count })}
          </button>
          {showSubmissions && detail && (
            <div className="submission-list">
              {(detail.submissions ?? []).length === 0 && (
                <p className="muted">{t('assignments.noSubmissions')}</p>
              )}
              {(detail.submissions ?? []).map((sub) => {
                const draft = drafts[sub.user_id] ?? { grade: '', feedback: '' };
                return (
                  <div key={sub.user_id} className="submission-item">
                    <div>
                      <strong>{sub.display_name || sub.user_id}</strong>
                      {sub.email && <span className="muted"> · {sub.email}</span>}
                      <span className="muted">
                        {' '}
                        · {t('assignments.submittedAt', { date: formatDate(sub.submitted_at) })}
                      </span>
                    </div>
                    <p className="resource-content">{sub.content}</p>
                    <div className="grade-form">
                      <label className="field">
                        <span>{t('assignments.grade')}</span>
                        <input
                          type="number"
                          min={0}
                          max={assignment.max_score}
                          step={1}
                          value={draft.grade}
                          onChange={(event) =>
                            setDrafts({
                              ...drafts,
                              [sub.user_id]: { ...draft, grade: event.target.value },
                            })
                          }
                        />
                      </label>
                      <label className="field grade-feedback">
                        <span>{t('assignments.feedback')}</span>
                        <textarea
                          rows={2}
                          maxLength={5000}
                          value={draft.feedback}
                          onChange={(event) =>
                            setDrafts({
                              ...drafts,
                              [sub.user_id]: { ...draft, feedback: event.target.value },
                            })
                          }
                        />
                      </label>
                      <div className="form-actions">
                        <button
                          type="button"
                          className="btn btn-small btn-primary"
                          onClick={() => void saveGrade(sub.user_id)}
                          disabled={busy}
                        >
                          {t('assignments.saveGrade')}
                        </button>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}
    </article>
  );
}
