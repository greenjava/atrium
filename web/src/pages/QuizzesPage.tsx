import { type FormEvent, useCallback, useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import {
  type ApiError,
  type Attempt,
  api,
  type CourseDetail,
  type Question,
  type QuestionOptionInput,
  type Quiz,
  type QuizDetail,
  type QuizQuestion,
} from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { GroupRestrictionEditor } from '../components/GroupRestrictionEditor';
import { useI18n } from '../i18n';

interface DraftOption {
  text: string;
  is_correct: boolean;
}

export function QuizzesPage() {
  const { t, lang } = useI18n();
  const { id } = useParams<{ id: string }>();

  const [course, setCourse] = useState<CourseDetail | null>(null);
  const [quizzes, setQuizzes] = useState<Quiz[] | null>(null);
  const [questions, setQuestions] = useState<Question[] | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const [prompt, setPrompt] = useState('');
  const [points, setPoints] = useState('1');
  const [questionType, setQuestionType] = useState<'multiple_choice' | 'short_answer'>(
    'multiple_choice',
  );
  const [multipleAnswers, setMultipleAnswers] = useState(false);
  const [partialCredit, setPartialCredit] = useState(false);
  const [draftOptions, setDraftOptions] = useState<DraftOption[]>([
    { text: '', is_correct: true },
    { text: '', is_correct: false },
  ]);

  const [quizTitle, setQuizTitle] = useState('');
  const [quizDescription, setQuizDescription] = useState('');
  const [quizDueAt, setQuizDueAt] = useState('');
  const [quizMaxAttempts, setQuizMaxAttempts] = useState('1');
  const [quizReviewMode, setQuizReviewMode] = useState<'immediate' | 'after_close' | 'never'>(
    'immediate',
  );
  const [quizPassScore, setQuizPassScore] = useState('0');

  const [activeQuiz, setActiveQuiz] = useState<QuizDetail | null>(null);
  const [editingQuizId, setEditingQuizId] = useState<string | null>(null);
  const [selectedQuestionIds, setSelectedQuestionIds] = useState<string[]>([]);
  const [answers, setAnswers] = useState<Record<string, string[]>>({});
  const [attemptResult, setAttemptResult] = useState<Attempt | null>(null);
  const [attempts, setAttempts] = useState<Attempt[] | null>(null);

  const load = useCallback(async () => {
    if (!id) return;
    try {
      const courseData = await api.getCourse(id);
      const quizData = await api.listQuizzes(id);
      setCourse(courseData);
      setQuizzes(quizData.quizzes);
      if (courseData.can_manage) {
        const questionData = await api.listQuestions(id);
        setQuestions(questionData.questions);
      } else {
        setQuestions(null);
      }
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

  const formatDate = (iso: string) => {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'short' }).format(date);
  };

  const run = async (action: () => Promise<unknown>, onSuccess?: () => void) => {
    setBusy(true);
    setError(null);
    try {
      await action();
      onSuccess?.();
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const addOption = () => setDraftOptions([...draftOptions, { text: '', is_correct: false }]);

  const removeOption = (index: number) => {
    if (draftOptions.length <= (questionType === 'short_answer' ? 1 : 2)) return;
    setDraftOptions(draftOptions.filter((_, i) => i !== index));
  };

  const updateOption = (index: number, patch: Partial<DraftOption>) => {
    setDraftOptions(
      draftOptions.map((option, i) => (i === index ? { ...option, ...patch } : option)),
    );
  };

  const setCorrect = (index: number, checked: boolean) => {
    if (multipleAnswers) {
      updateOption(index, { is_correct: checked });
      return;
    }
    setDraftOptions(
      draftOptions.map((option, i) => ({ ...option, is_correct: checked && i === index })),
    );
  };

  const toggleMultiple = (checked: boolean) => {
    setMultipleAnswers(checked);
    if (!checked) {
      let kept = false;
      setDraftOptions(
        draftOptions.map((option) => {
          const correct = option.is_correct && !kept;
          if (correct) kept = true;
          return { ...option, is_correct: correct };
        }),
      );
    }
  };

  const createQuestion = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    const options: QuestionOptionInput[] = draftOptions.map((option) => ({
      text: option.text,
      is_correct: questionType === 'short_answer' ? true : option.is_correct,
    }));
    void run(
      () =>
        api.createQuestion(id, {
          prompt,
          points: Number(points),
          type: questionType,
          multiple_answers: questionType === 'short_answer' ? false : multipleAnswers,
          partial_credit: questionType === 'short_answer' ? false : partialCredit,
          options,
        }),
      () => {
        setPrompt('');
        setPoints('1');
        setQuestionType('multiple_choice');
        setMultipleAnswers(false);
        setPartialCredit(false);
        setDraftOptions([
          { text: '', is_correct: true },
          { text: '', is_correct: false },
        ]);
      },
    );
  };

  const deleteQuestion = (questionId: string) => {
    if (!window.confirm(t('questions.deleteConfirm'))) return;
    void run(() => api.deleteQuestion(questionId));
  };

  const uploadAttachment = (questionId: string, file: File | null) => {
    if (!file) return;
    void run(() => api.uploadQuestionAttachment(questionId, file));
  };

  const deleteAttachment = (questionId: string) => {
    if (!window.confirm(t('questions.removeAttachmentConfirm'))) return;
    void run(() => api.deleteQuestionAttachment(questionId));
  };

  const createQuiz = (event: FormEvent) => {
    event.preventDefault();
    if (!id) return;
    const dueAt = quizDueAt ? new Date(quizDueAt).toISOString() : '';
    void run(
      () =>
        api.createQuiz(id, {
          title: quizTitle,
          description: quizDescription,
          due_at: dueAt,
          max_attempts: Number(quizMaxAttempts),
          review_mode: quizReviewMode,
          pass_score: Number(quizPassScore),
        }),
      () => {
        setQuizTitle('');
        setQuizDescription('');
        setQuizDueAt('');
        setQuizMaxAttempts('1');
        setQuizReviewMode('immediate');
        setQuizPassScore('0');
      },
    );
  };

  const deleteQuiz = (quizId: string) => {
    if (!window.confirm(t('quizzes.deleteConfirm'))) return;
    void run(
      () => api.deleteQuiz(quizId),
      () => {
        if (activeQuiz?.id === quizId) {
          setActiveQuiz(null);
          setEditingQuizId(null);
        }
      },
    );
  };

  const openForStudent = async (quizId: string) => {
    setBusy(true);
    setError(null);
    setAttemptResult(null);
    setAnswers({});
    try {
      const detail = await api.getQuiz(quizId);
      const attemptData = await api.listAttempts(quizId);
      setActiveQuiz(detail);
      setAttempts(attemptData.attempts);
      setEditingQuizId(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const openForManager = async (quizId: string, currentQuestions: Question[]) => {
    setBusy(true);
    setError(null);
    try {
      const detail = await api.getQuiz(quizId);
      const attemptData = await api.listAttempts(quizId);
      setActiveQuiz(detail);
      setAttempts(attemptData.attempts);
      setEditingQuizId(quizId);
      const existing = new Set(detail.questions.map((q) => q.id));
      setSelectedQuestionIds(currentQuestions.filter((q) => existing.has(q.id)).map((q) => q.id));
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const toggleQuestionSelection = (questionId: string, checked: boolean) => {
    if (checked) {
      setSelectedQuestionIds(
        selectedQuestionIds.includes(questionId)
          ? selectedQuestionIds
          : [...selectedQuestionIds, questionId],
      );
    } else {
      setSelectedQuestionIds(selectedQuestionIds.filter((qid) => qid !== questionId));
    }
  };

  const saveSelection = async () => {
    if (!activeQuiz) return;
    setBusy(true);
    setError(null);
    try {
      const detail = await api.setQuizQuestions(activeQuiz.id, selectedQuestionIds);
      setActiveQuiz(detail);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const toggleAnswer = (question: QuizQuestion, optionId: string, checked: boolean) => {
    const current = answers[question.id] ?? [];
    if (question.multiple_answers) {
      const next = checked
        ? current.includes(optionId)
          ? current
          : [...current, optionId]
        : current.filter((oid) => oid !== optionId);
      setAnswers({ ...answers, [question.id]: next });
    } else {
      setAnswers({ ...answers, [question.id]: checked ? [optionId] : [] });
    }
  };

  const submitAttempt = async (event: FormEvent) => {
    event.preventDefault();
    if (!activeQuiz) return;
    setBusy(true);
    setError(null);
    try {
      const result = await api.submitAttempt(activeQuiz.id, answers);
      setAttemptResult(result);
      setAnswers({});
      const [detail, attemptData] = await Promise.all([
        api.getQuiz(activeQuiz.id),
        api.listAttempts(activeQuiz.id),
      ]);
      setActiveQuiz(detail);
      setAttempts(attemptData.attempts);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const optionText = (question: QuizQuestion | undefined, ids: string[]) => {
    if (ids.length === 0) return t('quizzes.noAnswer');
    return ids
      .map((optionId) => question?.options.find((opt) => opt.id === optionId)?.text ?? optionId)
      .join(', ');
  };

  const reviewModeKey = (mode: Quiz['review_mode']) => {
    if (mode === 'never') return 'quizzes.reviewNever';
    if (mode === 'after_close') return 'quizzes.reviewAfterClose';
    return 'quizzes.reviewImmediate';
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

  const canManage = course.can_manage;
  const studentAttemptsLeft = activeQuiz
    ? activeQuiz.my_attempts_used < activeQuiz.max_attempts
    : false;

  return (
    <div className="stack-lg">
      <Link to={`/courses/${id}`} className="back-link">
        ← {t('course.back')}
      </Link>
      <div className="page-header">
        <div>
          <h1>{t('quizzes.title')}</h1>
          <p className="muted">{course.title}</p>
        </div>
      </div>
      <ErrorMessage error={error} />

      {canManage && (
        <section className="card" aria-labelledby="question-bank-heading">
          <h2 id="question-bank-heading">{t('questions.title')}</h2>
          {questions !== null && questions.length === 0 && (
            <p className="muted">{t('questions.empty')}</p>
          )}
          <div className="stack">
            {(questions ?? []).map((question) => (
              <article key={question.id} className="resource-item">
                <div className="assignment-head">
                  <div>
                    <strong>{question.prompt}</strong>
                    <p className="metadata">
                      {t('questions.pointsLabel')}: {question.points} ·{' '}
                      {question.type === 'short_answer'
                        ? t('questions.shortAnswerLabel')
                        : question.multiple_answers
                          ? t('questions.multipleLabel')
                          : t('questions.correctLabel')}
                      {question.partial_credit ? ` · ${t('questions.partialCreditLabel')}` : ''}
                    </p>
                  </div>
                  <button
                    type="button"
                    className="btn btn-small btn-ghost"
                    disabled={busy}
                    onClick={() => deleteQuestion(question.id)}
                  >
                    {t('questions.delete')}
                  </button>
                </div>
                {question.attachment && (
                  <div className="stack">
                    <img
                      className="question-attachment"
                      src={api.questionAttachmentUrl(question.id, question.attachment.created_at)}
                      alt={question.attachment.file_name}
                    />
                    <div className="metadata">
                      {t('questions.attachment')}: {question.attachment.file_name}{' '}
                      <button
                        type="button"
                        className="btn btn-small btn-ghost"
                        disabled={busy}
                        onClick={() => deleteAttachment(question.id)}
                      >
                        {t('questions.removeAttachment')}
                      </button>
                    </div>
                  </div>
                )}
                <label className="field">
                  <span>
                    {question.attachment
                      ? t('questions.replaceAttachment')
                      : t('questions.uploadAttachment')}
                  </span>
                  <input
                    type="file"
                    accept="image/png,image/jpeg,image/gif,image/webp"
                    disabled={busy}
                    onChange={(event) => {
                      uploadAttachment(question.id, event.target.files?.[0] ?? null);
                      event.target.value = '';
                    }}
                  />
                </label>
                <ul className="resource-list">
                  {question.options.map((option) => (
                    <li key={option.id} className="option-line">
                      <span className={option.is_correct ? 'badge badge-accent' : 'badge'}>
                        {option.is_correct ? t('questions.correctLabel') : '—'}
                      </span>{' '}
                      {option.text}
                    </li>
                  ))}
                </ul>
              </article>
            ))}
          </div>

          <form className="form" onSubmit={createQuestion}>
            <h3>{t('questions.add')}</h3>
            <label className="field">
              <span>{t('questions.promptLabel')}</span>
              <textarea
                required
                rows={2}
                maxLength={1000}
                value={prompt}
                onChange={(event) => setPrompt(event.target.value)}
              />
            </label>
            <div className="form-grid two-col-compact">
              <label className="field">
                <span>{t('questions.typeLabel')}</span>
                <select
                  value={questionType}
                  onChange={(event) => {
                    const next = event.target.value as 'multiple_choice' | 'short_answer';
                    setQuestionType(next);
                    if (next === 'short_answer') {
                      setMultipleAnswers(false);
                      setPartialCredit(false);
                      setDraftOptions([{ text: '', is_correct: true }]);
                    } else {
                      setDraftOptions([
                        { text: '', is_correct: true },
                        { text: '', is_correct: false },
                      ]);
                    }
                  }}
                >
                  <option value="multiple_choice">{t('questions.typeMultipleChoice')}</option>
                  <option value="short_answer">{t('questions.typeShortAnswer')}</option>
                </select>
              </label>
              <label className="field">
                <span>{t('questions.pointsLabel')}</span>
                <input
                  required
                  type="number"
                  min={1}
                  max={100}
                  step={1}
                  value={points}
                  onChange={(event) => setPoints(event.target.value)}
                />
              </label>
              {questionType === 'multiple_choice' && (
                <>
                  <label className="field checkbox-field">
                    <input
                      type="checkbox"
                      checked={multipleAnswers}
                      onChange={(event) => toggleMultiple(event.target.checked)}
                    />
                    <span>{t('questions.multipleLabel')}</span>
                  </label>
                  <label className="field checkbox-field">
                    <input
                      type="checkbox"
                      checked={partialCredit}
                      disabled={!multipleAnswers}
                      onChange={(event) => setPartialCredit(event.target.checked)}
                    />
                    <span>{t('questions.partialCreditLabel')}</span>
                  </label>
                </>
              )}
            </div>
            <div className="stack">
              {draftOptions.map((option, index) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: draft options have no stable id
                <div key={index} className="option-row">
                  <label className="field">
                    <span>
                      {questionType === 'short_answer'
                        ? t('questions.acceptedAnswerLabel', { index: index + 1 })
                        : t('questions.optionLabel', { index: index + 1 })}
                    </span>
                    <input
                      required
                      maxLength={500}
                      value={option.text}
                      onChange={(event) => updateOption(index, { text: event.target.value })}
                    />
                  </label>
                  {questionType === 'multiple_choice' && (
                    <label className="checkbox-field">
                      <input
                        type="checkbox"
                        checked={option.is_correct}
                        onChange={(event) => setCorrect(index, event.target.checked)}
                      />
                      <span>{t('questions.correctLabel')}</span>
                    </label>
                  )}
                  {draftOptions.length > (questionType === 'short_answer' ? 1 : 2) && (
                    <button
                      type="button"
                      className="btn btn-small btn-ghost"
                      onClick={() => removeOption(index)}
                    >
                      {t('questions.removeOption')}
                    </button>
                  )}
                </div>
              ))}
            </div>
            <div className="form-actions">
              <button type="button" className="btn btn-small btn-ghost" onClick={addOption}>
                {t('questions.addOption')}
              </button>
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('questions.create')}
              </button>
            </div>
          </form>
        </section>
      )}

      <section className="stack" aria-labelledby="quizzes-heading">
        <h2 id="quizzes-heading">{t('quizzes.title')}</h2>
        {quizzes !== null && quizzes.length === 0 && <p className="muted">{t('quizzes.empty')}</p>}
        {(quizzes ?? []).map((quiz) => (
          <article key={quiz.id} className="card quiz-card">
            <div className="assignment-head">
              <div>
                <h3>{quiz.title}</h3>
                {quiz.description && <p className="muted">{quiz.description}</p>}
                <p className="metadata">
                  {quiz.due_at
                    ? t('quizzes.due', { date: formatDate(quiz.due_at) })
                    : t('quizzes.noDue')}{' '}
                  · {t('quizzes.questionCount', { count: quiz.question_count })} ·{' '}
                  {t('quizzes.maxScore', { score: quiz.max_score })} ·{' '}
                  {t('quizzes.attemptsUsed', {
                    used: quiz.my_attempts_used,
                    max: quiz.max_attempts,
                  })}
                  {quiz.pass_score > 0
                    ? ` · ${t('quizzes.passScoreLabel', { score: quiz.pass_score })}`
                    : ''}
                  {` · ${t(reviewModeKey(quiz.review_mode))}`}
                </p>
              </div>
              <div className="form-actions">
                {canManage ? (
                  <>
                    <button
                      type="button"
                      className="btn btn-small btn-ghost"
                      disabled={busy}
                      onClick={() => void openForManager(quiz.id, questions ?? [])}
                    >
                      {t('quizzes.editQuiz')}
                    </button>
                    <button
                      type="button"
                      className="btn btn-small btn-danger"
                      disabled={busy}
                      onClick={() => deleteQuiz(quiz.id)}
                    >
                      {t('quizzes.delete')}
                    </button>
                  </>
                ) : (
                  <button
                    type="button"
                    className="btn btn-small btn-primary"
                    disabled={busy}
                    onClick={() => void openForStudent(quiz.id)}
                  >
                    {t('quizzes.openQuiz')}
                  </button>
                )}
              </div>
            </div>
            {canManage && (
              <GroupRestrictionEditor
                courseId={quiz.course_id}
                contentType="quiz"
                contentId={quiz.id}
              />
            )}
          </article>
        ))}

        {canManage && (
          <form className="card form" onSubmit={createQuiz}>
            <h3>{t('quizzes.add')}</h3>
            <label className="field">
              <span>{t('quizzes.titleLabel')}</span>
              <input
                required
                maxLength={200}
                value={quizTitle}
                onChange={(event) => setQuizTitle(event.target.value)}
              />
            </label>
            <label className="field">
              <span>{t('quizzes.descriptionLabel')}</span>
              <textarea
                rows={2}
                maxLength={5000}
                value={quizDescription}
                onChange={(event) => setQuizDescription(event.target.value)}
              />
            </label>
            <div className="form-grid two-col-compact">
              <label className="field">
                <span>{t('quizzes.dueLabel')}</span>
                <input
                  type="datetime-local"
                  value={quizDueAt}
                  onChange={(event) => setQuizDueAt(event.target.value)}
                />
              </label>
              <label className="field">
                <span>{t('quizzes.maxAttemptsLabel')}</span>
                <input
                  required
                  type="number"
                  min={1}
                  max={20}
                  step={1}
                  value={quizMaxAttempts}
                  onChange={(event) => setQuizMaxAttempts(event.target.value)}
                />
              </label>
              <label className="field">
                <span>{t('quizzes.reviewModeLabel')}</span>
                <select
                  value={quizReviewMode}
                  onChange={(event) =>
                    setQuizReviewMode(event.target.value as 'immediate' | 'after_close' | 'never')
                  }
                >
                  <option value="immediate">{t('quizzes.reviewImmediate')}</option>
                  <option value="after_close">{t('quizzes.reviewAfterClose')}</option>
                  <option value="never">{t('quizzes.reviewNever')}</option>
                </select>
              </label>
              <label className="field">
                <span>{t('quizzes.passScoreLabel')}</span>
                <input
                  type="number"
                  min={0}
                  max={1000}
                  step={1}
                  value={quizPassScore}
                  onChange={(event) => setQuizPassScore(event.target.value)}
                />
              </label>
            </div>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={busy}>
                {t('quizzes.create')}
              </button>
            </div>
          </form>
        )}
      </section>

      {activeQuiz && (
        <section className="card stack" aria-labelledby="active-quiz-heading">
          <div className="assignment-head">
            <h2 id="active-quiz-heading">{activeQuiz.title}</h2>
            <button
              type="button"
              className="btn btn-small btn-ghost"
              onClick={() => {
                setActiveQuiz(null);
                setEditingQuizId(null);
                setAttemptResult(null);
                setAttempts(null);
              }}
            >
              {t('quizzes.close')}
            </button>
          </div>

          {canManage && editingQuizId === activeQuiz.id && (
            <>
              <h3>{t('quizzes.selectQuestions')}</h3>
              {(questions ?? []).length === 0 && (
                <p className="muted">{t('quizzes.noQuestions')}</p>
              )}
              <div className="stack">
                {(questions ?? []).map((question) => (
                  <label key={question.id} className="checkbox-field">
                    <input
                      type="checkbox"
                      checked={selectedQuestionIds.includes(question.id)}
                      onChange={(event) =>
                        toggleQuestionSelection(question.id, event.target.checked)
                      }
                    />
                    <span>
                      {question.prompt} ({question.points})
                    </span>
                  </label>
                ))}
              </div>
              <div className="form-actions">
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={busy}
                  onClick={() => void saveSelection()}
                >
                  {t('quizzes.saveQuestions')}
                </button>
              </div>
            </>
          )}

          {!canManage && activeQuiz.questions.length > 0 && (
            <form className="form" onSubmit={submitAttempt}>
              {activeQuiz.questions.map((question) => {
                const selected = answers[question.id] ?? [];
                return (
                  <fieldset key={question.id} className="quiz-question">
                    <legend>
                      {question.position}. {question.prompt} ({question.points})
                    </legend>
                    {question.attachment && (
                      <img
                        className="question-attachment"
                        src={api.questionAttachmentUrl(question.id, question.attachment.created_at)}
                        alt={question.attachment.file_name}
                      />
                    )}
                    {question.type === 'short_answer' ? (
                      <label className="field">
                        <span>{t('questions.shortAnswerLabel')}</span>
                        <input
                          maxLength={500}
                          value={selected[0] ?? ''}
                          onChange={(event) =>
                            setAnswers({
                              ...answers,
                              [question.id]: event.target.value ? [event.target.value] : [],
                            })
                          }
                        />
                      </label>
                    ) : (
                      question.options.map((option) => (
                        <label key={option.id} className="option-choice">
                          <input
                            type={question.multiple_answers ? 'checkbox' : 'radio'}
                            name={`question-${question.id}`}
                            checked={selected.includes(option.id)}
                            onChange={(event) =>
                              toggleAnswer(question, option.id, event.target.checked)
                            }
                          />
                          <span>{option.text}</span>
                        </label>
                      ))
                    )}
                  </fieldset>
                );
              })}
              <div className="form-actions">
                <button
                  type="submit"
                  className="btn btn-primary"
                  disabled={busy || !studentAttemptsLeft}
                >
                  {t('quizzes.submitAttempt')}
                </button>
                {!studentAttemptsLeft && (
                  <span className="muted">{t('quizzes.noAttemptsLeft')}</span>
                )}
              </div>
            </form>
          )}

          {attemptResult && (
            <div className="attempt-result">
              <h3>{t('quizzes.result')}</h3>
              <p className="attempt-score">
                {t('quizzes.score', { score: attemptResult.score, max: attemptResult.max_score })}{' '}
                {activeQuiz.pass_score > 0 && (
                  <span className={attemptResult.passed ? 'badge badge-accent' : 'badge'}>
                    {attemptResult.passed ? t('quizzes.passed') : t('quizzes.notPassed')}
                  </span>
                )}
              </p>
              {attemptResult.answers === undefined && (
                <p className="muted">{t('quizzes.answersHidden')}</p>
              )}
              {(attemptResult.answers ?? []).map((answer) => {
                const question = activeQuiz.questions.find((q) => q.id === answer.question_id);
                const correct = answer.awarded_points === answer.points && answer.points > 0;
                return (
                  <div key={answer.question_id} className="attempt-answer">
                    <strong>{question?.prompt ?? answer.question_id}</strong>{' '}
                    <span className={correct ? 'badge badge-accent' : 'badge'}>
                      {correct ? t('quizzes.correct') : t('quizzes.wrong')} ·{' '}
                      {answer.awarded_points}/{answer.points}
                    </span>
                    <p className="metadata">
                      {t('quizzes.yourAnswer')}: {optionText(question, answer.selected_option_ids)}
                    </p>
                    <p className="metadata">
                      {t('quizzes.correctAnswer')}:{' '}
                      {optionText(question, answer.correct_option_ids)}
                    </p>
                  </div>
                );
              })}
              <div className="form-actions">
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  onClick={() => setAttemptResult(null)}
                >
                  {t('quizzes.close')}
                </button>
              </div>
            </div>
          )}

          {attempts !== null && (
            <div className="stack">
              <h3>{canManage ? t('quizzes.results') : t('quizzes.yourAttempts')}</h3>
              {attempts.length === 0 && (
                <p className="muted">
                  {canManage ? t('quizzes.noResults') : t('quizzes.noAttempts')}
                </p>
              )}
              <ul className="member-list">
                {attempts.map((attempt) => (
                  <li key={attempt.id} className="member-item">
                    <div>
                      {canManage && (
                        <strong>
                          {attempt.display_name || attempt.user_id}
                          {attempt.email ? ` · ${attempt.email}` : ''} ·{' '}
                        </strong>
                      )}
                      <span className="muted">{formatDate(attempt.submitted_at)} · </span>
                      <span className="badge">
                        {t('quizzes.score', { score: attempt.score, max: attempt.max_score })}
                      </span>
                      {activeQuiz.pass_score > 0 && (
                        <>
                          {' '}
                          <span className={attempt.passed ? 'badge badge-accent' : 'badge'}>
                            {attempt.passed ? t('quizzes.passed') : t('quizzes.notPassed')}
                          </span>
                        </>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </section>
      )}
    </div>
  );
}
