import { type FormEvent, useState } from 'react';
import { type ApiError, type Assignment, type AssignmentDetail, api } from '../api';
import { useI18n } from '../i18n';
import { ErrorMessage } from './ErrorMessage';
import { GroupRestrictionEditor } from './GroupRestrictionEditor';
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
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [fileInputKey, setFileInputKey] = useState(0);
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

  const uploadAttachment = async (event: FormEvent) => {
    event.preventDefault();
    if (!uploadFile) return;
    setBusy(true);
    setError(null);
    try {
      await api.uploadSubmissionFile(assignment.id, uploadFile);
      setUploadFile(null);
      setFileInputKey((key) => key + 1);
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const removeFile = async (fileId: string) => {
    setBusy(true);
    setError(null);
    try {
      await api.deleteSubmissionFile(assignment.id, fileId);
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

      {canSubmit && (
        <div className="stack">
          <strong>{t('assignments.files')}</strong>
          {(submission?.files ?? []).length === 0 ? (
            <p className="muted">{t('assignments.noFiles')}</p>
          ) : (
            <ul className="file-list">
              {(submission?.files ?? []).map((file) => (
                <li key={file.id} className="file-item">
                  <a
                    href={`/api/v1/assignments/${assignment.id}/submission/files/${file.id}`}
                    target="_blank"
                    rel="noreferrer noopener"
                  >
                    {file.file_name}
                  </a>
                  <span className="muted"> ({(file.file_size / 1024).toFixed(1)} KiB)</span>
                  <button
                    type="button"
                    className="btn btn-small btn-ghost"
                    disabled={busy}
                    onClick={() => void removeFile(file.id)}
                  >
                    {t('assignments.deleteFile')}
                  </button>
                </li>
              ))}
            </ul>
          )}
          <form className="form-inline" onSubmit={uploadAttachment}>
            <label className="field">
              <span>{t('assignments.uploadFile')}</span>
              <input
                key={fileInputKey}
                type="file"
                onChange={(event) => setUploadFile(event.target.files?.[0] ?? null)}
              />
              <span className="hint">{t('assignments.fileHint')}</span>
            </label>
            <div className="form-actions">
              <button
                type="submit"
                className="btn btn-small btn-primary"
                disabled={busy || !uploadFile}
              >
                {t('assignments.uploadFile')}
              </button>
            </div>
          </form>
        </div>
      )}

      {assignment.can_manage && (
        <GroupRestrictionEditor
          courseId={assignment.course_id}
          contentType="assignment"
          contentId={assignment.id}
        />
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
                    {sub.content && <p className="resource-content">{sub.content}</p>}
                    {(sub.files ?? []).length > 0 && (
                      <ul className="file-list">
                        {(sub.files ?? []).map((file) => (
                          <li key={file.id} className="file-item">
                            <a
                              href={`/api/v1/assignments/${assignment.id}/submission/files/${file.id}`}
                              target="_blank"
                              rel="noreferrer noopener"
                            >
                              {file.file_name}
                            </a>
                            <span className="muted">
                              {' '}
                              ({(file.file_size / 1024).toFixed(1)} KiB)
                            </span>
                          </li>
                        ))}
                      </ul>
                    )}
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
