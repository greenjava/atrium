export interface User {
  id: string;
  email: string;
  display_name: string;
}

export interface MeResponse {
  user: User;
  role: 'owner' | 'teacher' | 'student';
  org_id: string;
  csrf_token: string;
}

export interface AuthResponse {
  user?: User;
  csrf_token?: string;
  mfa_required?: boolean;
  challenge_token?: string;
}

export interface AuthProviders {
  oidc_enabled: boolean;
  oidc_label?: string;
  oidc_login_url?: string;
  saml_enabled?: boolean;
  saml_label?: string;
  saml_login_url?: string;
}

export interface MFAStatus {
  enabled: boolean;
}

export interface MFASetup {
  secret: string;
  otpauth_url: string;
}

export interface ModuleManifest {
  id: string;
  version: string;
  description: string;
  dependencies?: string[];
}

export interface MetaResponse {
  name: string;
  version: string;
  modules: ModuleManifest[];
}

export interface CourseSummary {
  id: string;
  org_id: string;
  title: string;
  summary: string;
  created_by: string;
  created_at: string;
  updated_at: string;
  can_manage: boolean;
  enrolled: boolean;
}

export interface Section {
  id: string;
  course_id: string;
  title: string;
  position: number;
  created_at: string;
}

export type ResourceType = 'page' | 'url' | 'image';

export interface Resource {
  id: string;
  course_id: string;
  section_id: string;
  type: ResourceType;
  title: string;
  content?: string;
  url?: string;
  mime_type?: string;
  file_name?: string;
  file_size?: number;
  thumbnail_mime?: string;
  thumbnail_size?: number;
  resized_mime?: string;
  resized_size?: number;
  position: number;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface Enrolment {
  course_id: string;
  user_id: string;
  role: 'teacher' | 'student';
  created_at: string;
  email: string;
  display_name: string;
}

export interface CourseDetail extends CourseSummary {
  sections: Section[];
  resources: Resource[];
  enrolments?: Enrolment[];
}

export interface Announcement {
  id: string;
  course_id: string;
  author_id: string;
  author_name: string;
  title: string;
  body: string;
  created_at: string;
  updated_at: string;
}

export interface Submission {
  assignment_id: string;
  user_id: string;
  content: string;
  submitted_at: string;
  updated_at: string;
  grade: number | null;
  feedback: string;
  graded_at: string;
  graded_by: string;
  email?: string;
  display_name?: string;
  files?: SubmissionFile[];
}

export interface SubmissionFile {
  id: string;
  assignment_id: string;
  user_id: string;
  file_name: string;
  mime_type: string;
  file_size: number;
  created_at: string;
}

export interface Assignment {
  id: string;
  course_id: string;
  title: string;
  description: string;
  due_at: string;
  max_score: number;
  created_by: string;
  created_at: string;
  updated_at: string;
  can_manage: boolean;
  my_submission?: Submission;
  submission_count: number;
  graded_count: number;
}

export interface AssignmentDetail extends Assignment {
  submissions?: Submission[];
}

export interface QuestionOption {
  id: string;
  text: string;
  position: number;
  is_correct?: boolean;
}

export interface QuestionAttachment {
  id: string;
  file_name: string;
  mime_type: string;
  file_size: number;
  created_at: string;
}

export interface Question {
  id: string;
  course_id: string;
  prompt: string;
  points: number;
  type: 'multiple_choice' | 'short_answer';
  multiple_answers: boolean;
  partial_credit: boolean;
  options: QuestionOption[];
  attachment?: QuestionAttachment;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface QuestionOptionInput {
  text: string;
  is_correct: boolean;
}

export interface QuestionInput {
  prompt: string;
  points: number;
  type: 'multiple_choice' | 'short_answer';
  multiple_answers: boolean;
  partial_credit: boolean;
  options: QuestionOptionInput[];
}

export interface Quiz {
  id: string;
  course_id: string;
  title: string;
  description: string;
  due_at: string;
  max_attempts: number;
  review_mode: 'immediate' | 'after_close' | 'never';
  pass_score: number;
  question_count: number;
  max_score: number;
  can_manage: boolean;
  my_attempts_used: number;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface QuizQuestion {
  id: string;
  prompt: string;
  points: number;
  type: 'multiple_choice' | 'short_answer';
  multiple_answers: boolean;
  partial_credit: boolean;
  position: number;
  options: QuestionOption[];
  attachment?: QuestionAttachment;
}

export interface QuizDetail extends Quiz {
  questions: QuizQuestion[];
}

export interface AttemptAnswer {
  question_id: string;
  selected_option_ids: string[];
  correct_option_ids: string[];
  points: number;
  awarded_points: number;
}

export interface Attempt {
  id: string;
  quiz_id: string;
  user_id: string;
  submitted_at: string;
  score: number;
  max_score: number;
  passed: boolean;
  email?: string;
  display_name?: string;
  answers?: AttemptAnswer[];
}

export type OrgRole = 'owner' | 'teacher' | 'student';

export interface OrgMember {
  user_id: string;
  email: string;
  display_name: string;
  role: OrgRole;
  joined_at: string;
}

export interface AuditEvent {
  id: string;
  org_id: string;
  actor_id: string;
  action: string;
  target_type: string;
  target_id: string;
  metadata: Record<string, unknown>;
  created_at: string;
}

export interface AuditEventsResponse {
  events: AuditEvent[];
  total: number;
  limit: number;
  offset: number;
}

export interface PluginAction {
  name: string;
  description?: string;
}

export interface PluginSettingOption {
  value: string;
  label: string;
}

export interface PluginSetting {
  key: string;
  label: string;
  description?: string;
  type: 'string' | 'secret' | 'boolean' | 'number' | 'select';
  required?: boolean;
  default?: unknown;
  options?: PluginSettingOption[];
  max_length?: number;
}

export interface PluginSignature {
  state: 'verified' | 'unsigned' | 'invalid' | string;
  key_id?: string;
}

export interface PluginWidgetDeclaration {
  id: string;
  slot: string;
  title?: string;
  description?: string;
  action: string;
}

export interface WidgetElement {
  type: string;
  text?: string;
  label?: string;
  value?: string;
  href?: string;
  items?: string[];
  tone?: string;
}

export interface SearchResult {
  type: string;
  id: string;
  title: string;
  snippet?: string;
  url: string;
  course_id?: string;
  course_title?: string;
}

export interface SearchResponse {
  query: string;
  results: SearchResult[];
  count: number;
}

export interface PluginWidget {
  plugin_id: string;
  plugin_name: string;
  widget_id: string;
  slot: string;
  title: string;
  elements: WidgetElement[];
}

export interface PluginInfo {
  id: string;
  name: string;
  description: string;
  version: string;
  api_version?: number;
  runtime?: string;
  endpoint?: string;
  auth_token_env?: string;
  entrypoint?: string;
  capabilities?: string[];
  events?: string[];
  actions?: PluginAction[];
  settings?: PluginSetting[];
  widgets?: PluginWidgetDeclaration[];
  signature?: PluginSignature;
  status: string;
  error?: string;
}

export interface PluginSettings {
  plugin_id: string;
  schema: PluginSetting[];
  values: Record<string, unknown>;
  secrets_set?: Record<string, boolean>;
}

export interface JobSchedule {
  id: string;
  type: string;
  interval_seconds: number;
  enabled: boolean;
  next_run_at: string;
  last_run_at: string;
  created_at: string;
  updated_at: string;
}

export interface JobRun {
  id: string;
  job_type: string;
  status: string;
  started_at: string;
  finished_at: string;
  error?: string;
}

export interface JobsResponse {
  schedules: JobSchedule[];
  runs: JobRun[];
}

export interface Invitation {
  id: string;
  email: string;
  role: OrgRole;
  expires_at: string;
  accepted_at?: string;
  created_at: string;
  invited_by: string;
}

export interface GradeItem {
  key: string;
  type: 'manual' | 'assignment' | 'quiz';
  title: string;
  max_score: number;
  editable: boolean;
  manual_id?: string;
}

export interface GradeCategory {
  id: string;
  course_id: string;
  title: string;
  weight: number;
  position: number;
  item_keys: string[];
  created_at: string;
  updated_at: string;
}

export interface GradeRow {
  user_id: string;
  email: string;
  display_name: string;
  scores: Record<string, number>;
  feedbacks?: Record<string, string>;
  total_earned: number;
  total_max: number;
  percentage: number;
  category_percentages?: Record<string, number>;
}

export interface Gradebook {
  course_id: string;
  can_manage: boolean;
  weighted: boolean;
  categories: GradeCategory[];
  items: GradeItem[];
  rows: GradeRow[];
}

export interface ManualGrade {
  item_id: string;
  user_id: string;
  grade: number;
  feedback: string;
  updated_at: string;
  updated_by: string;
}

export interface Cohort {
  id: string;
  org_id: string;
  name: string;
  description: string;
  member_ids: string[];
  member_count: number;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface CourseGroup {
  id: string;
  course_id: string;
  name: string;
  description: string;
  member_ids: string[];
  member_count: number;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface Forum {
  id: string;
  course_id: string;
  title: string;
  description: string;
  created_by: string;
  created_at: string;
  updated_at: string;
  can_manage: boolean;
  discussion_count: number;
}

export interface Discussion {
  id: string;
  forum_id: string;
  title: string;
  body: string;
  author_id: string;
  author_name: string;
  created_at: string;
  updated_at: string;
  post_count: number;
}

export interface ForumPost {
  id: string;
  discussion_id: string;
  author_id: string;
  author_name: string;
  body: string;
  created_at: string;
}

export interface ForumDetail extends Forum {
  discussions: Discussion[];
}

export interface DiscussionDetail extends Discussion {
  posts: ForumPost[];
}

export interface CalendarEvent {
  id: string;
  key: string;
  type: 'event' | 'assignment' | 'quiz';
  title: string;
  description: string;
  starts_at: string;
  ends_at: string;
  editable: boolean;
}

export interface CompletionSettings {
  enabled: boolean;
  require_assignments: boolean;
  require_quizzes: boolean;
  min_grade_percent: number;
}

export interface StudentCompletion {
  user_id: string;
  email: string;
  display_name: string;
  assignments_submitted: number;
  assignment_total: number;
  quizzes_attempted: number;
  quizzes_passed: number;
  quiz_total: number;
  grade_percentage: number;
  meets_criteria: boolean;
  complete: boolean;
  completed_at?: string;
}

export interface CompletionReport {
  course_id: string;
  course_title: string;
  enabled: boolean;
  settings: CompletionSettings;
  student_count: number;
  completed_count: number;
  students: StudentCompletion[];
}

export interface CourseFile {
  id: string;
  course_id: string;
  title: string;
  file_name: string;
  mime_type: string;
  file_size: number;
  description: string;
  uploaded_by: string;
  uploader_name?: string;
  created_at: string;
  can_manage: boolean;
}

export interface Webhook {
  id: string;
  org_id: string;
  url: string;
  secret?: string;
  events: string[];
  description: string;
  enabled: boolean;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface WebhookDelivery {
  id: string;
  webhook_id: string;
  event: string;
  status: string;
  attempts: number;
  last_status: number;
  last_error?: string;
  created_at: string;
  updated_at: string;
  delivered_at?: string;
}

export interface AppNotification {
  id: string;
  org_id: string;
  user_id: string;
  type: string;
  title: string;
  body: string;
  link: string;
  read_at?: string;
  created_at: string;
}

export interface NotificationPreferences {
  email_enabled: boolean;
}

export interface ReportStudent {
  user_id: string;
  email: string;
  display_name: string;
  scores: Record<string, number>;
  total_earned: number;
  total_max: number;
  percentage: number;
}

export interface ReportAssignment {
  id: string;
  title: string;
  due_at: string;
  max_score: number;
  submitted: number;
  graded: number;
  submission_rate: number;
}

export interface ReportQuiz {
  id: string;
  title: string;
  due_at: string;
  max_score: number;
  attempts: number;
  average_score: number;
  passed: number;
}

export interface CourseReport {
  generated_at: string;
  course_id: string;
  course_title: string;
  summary: {
    student_count: number;
    assignment_count: number;
    quiz_count: number;
    average_percentage: number;
  };
  items: { key: string; title: string; max_score: number }[];
  students: ReportStudent[];
  assignments: ReportAssignment[];
  quizzes: ReportQuiz[];
}

export interface ScormItem {
  id: string;
  title: string;
  launch_path?: string;
  items?: ScormItem[];
}

export interface ScormPackage {
  id: string;
  course_id: string;
  title: string;
  version: string;
  launch_path: string;
  items?: ScormItem[];
  file_size: number;
  created_by: string;
  created_at: string;
  can_manage: boolean;
}

export interface ScormItemAttemptSummary {
  item_id: string;
  status: string;
  score: number;
  max_score: number;
  lesson_location?: string;
  session_time_seconds: number;
  updated_at: string;
}

export interface ScormAttempt {
  package_id: string;
  user_id: string;
  status: string;
  score: number;
  max_score: number;
  updated_at: string;
  items?: ScormItemAttemptSummary[];
}

export interface ScormItemAttempt {
  package_id: string;
  item_id: string;
  user_id: string;
  status: string;
  score: number;
  max_score: number;
  lesson_location?: string;
  suspend_data?: string;
  session_time_seconds: number;
  cmi_data?: Record<string, string>;
  updated_at: string;
}

export interface ScormItemAttemptInput {
  status: string;
  score: number;
  max_score: number;
  lesson_location: string;
  suspend_data: string;
  session_time_seconds: number;
  cmi_data: Record<string, string>;
}

export interface LtiTool {
  id: string;
  org_id: string;
  name: string;
  client_id: string;
  deployment_id: string;
  initiate_login_url: string;
  launch_url: string;
  jwks_url?: string;
  created_by: string;
  created_at: string;
}

export interface LtiToolInput {
  name: string;
  client_id: string;
  deployment_id: string;
  initiate_login_url: string;
  launch_url: string;
  jwks_url?: string;
}

export interface LtiDeepLink {
  id: string;
  tool_id: string;
  tool_name?: string;
  course_id: string;
  title: string;
  url: string;
  custom?: Record<string, unknown>;
  created_by: string;
  created_at: string;
}

export class ApiError extends Error {
  status: number;
  code: string;
  fields?: Record<string, string>;

  constructor(status: number, code: string, message: string, fields?: Record<string, string>) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.fields = fields;
  }
}

let csrfToken: string | null = null;
let unauthorizedHandler: (() => void) | null = null;

export function setCSRFToken(token: string | null): void {
  csrfToken = token;
}

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  body?: unknown;
  headers?: Record<string, string>;
  skipUnauthorized?: boolean;
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const method = options.method ?? 'GET';
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...(options.headers ?? {}),
  };
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
  }
  if (method !== 'GET' && csrfToken) {
    headers['X-CSRF-Token'] = csrfToken;
  }

  let response: Response;
  try {
    response = await fetch(`/api/v1${path}`, {
      method,
      headers,
      credentials: 'same-origin',
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    });
  } catch {
    throw new ApiError(0, 'network_error', 'Cannot reach the server');
  }

  if (response.status === 204) {
    return undefined as T;
  }

  const text = await response.text();
  let payload: unknown;
  if (text) {
    try {
      payload = JSON.parse(text);
    } catch {
      payload = undefined;
    }
  }

  if (!response.ok) {
    const envelope = payload as
      | { error?: { code?: string; message?: string; fields?: Record<string, string> } }
      | undefined;
    const err = envelope?.error;
    const apiError = new ApiError(
      response.status,
      err?.code ?? 'http_error',
      err?.message ?? response.statusText,
      err?.fields,
    );
    if (response.status === 401 && !options.skipUnauthorized && unauthorizedHandler) {
      unauthorizedHandler();
    }
    throw apiError;
  }

  return payload as T;
}

export const api = {
  me: () => request<MeResponse>('/auth/me'),
  meta: () => request<MetaResponse>('/meta'),
  register: (input: {
    email: string;
    password: string;
    display_name: string;
    invite_token?: string;
  }) =>
    request<AuthResponse>('/auth/register', {
      method: 'POST',
      body: input,
      skipUnauthorized: true,
    }),
  login: (input: { email: string; password: string }) =>
    request<AuthResponse>('/auth/login', { method: 'POST', body: input, skipUnauthorized: true }),
  logout: () => request<void>('/auth/logout', { method: 'POST' }),
  forgotPassword: (email: string) =>
    request<void>('/auth/password/forgot', {
      method: 'POST',
      body: { email },
      skipUnauthorized: true,
    }),
  resetPassword: (token: string, password: string) =>
    request<void>('/auth/password/reset', {
      method: 'POST',
      body: { token, password },
      skipUnauthorized: true,
    }),
  verifyMFA: (challengeToken: string, code: string) =>
    request<AuthResponse>('/auth/mfa/verify', {
      method: 'POST',
      body: { challenge_token: challengeToken, code },
      skipUnauthorized: true,
    }),
  authProviders: () => request<AuthProviders>('/auth/providers', { skipUnauthorized: true }),
  mfaStatus: () => request<MFAStatus>('/auth/mfa'),
  setupMFA: () => request<MFASetup>('/auth/mfa/setup', { method: 'POST' }),
  enableMFA: (code: string) =>
    request<void>('/auth/mfa/enable', { method: 'POST', body: { code } }),
  disableMFA: (password: string, code: string) =>
    request<void>('/auth/mfa/disable', { method: 'POST', body: { password, code } }),
  listCourses: () => request<{ courses: CourseSummary[] }>('/courses'),
  getCourse: (id: string) => request<CourseDetail>(`/courses/${id}`),
  createCourse: (input: { title: string; summary: string }) =>
    request<CourseDetail>('/courses', { method: 'POST', body: input }),
  updateCourse: (id: string, input: { title?: string; summary?: string }) =>
    request<CourseSummary>(`/courses/${id}`, { method: 'PATCH', body: input }),
  deleteCourse: (id: string) => request<void>(`/courses/${id}`, { method: 'DELETE' }),
  createSection: (courseId: string, input: { title: string }) =>
    request<Section>(`/courses/${courseId}/sections`, { method: 'POST', body: input }),
  createResource: (
    courseId: string,
    input: {
      section_id: string;
      type: ResourceType;
      title: string;
      content?: string;
      url?: string;
    },
  ) => request<Resource>(`/courses/${courseId}/resources`, { method: 'POST', body: input }),
  uploadImageResource: async (courseId: string, formData: FormData): Promise<Resource> => {
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (csrfToken) {
      headers['X-CSRF-Token'] = csrfToken;
    }
    let response: Response;
    try {
      response = await fetch(`/api/v1/courses/${courseId}/resources/image`, {
        method: 'POST',
        headers,
        credentials: 'same-origin',
        body: formData,
      });
    } catch {
      throw new ApiError(0, 'network_error', 'Cannot reach the server');
    }
    const text = await response.text();
    let payload: unknown;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = undefined;
      }
    }
    if (!response.ok) {
      const envelope = payload as
        | { error?: { code?: string; message?: string; fields?: Record<string, string> } }
        | undefined;
      const err = envelope?.error;
      if (response.status === 401 && unauthorizedHandler) {
        unauthorizedHandler();
      }
      throw new ApiError(
        response.status,
        err?.code ?? 'http_error',
        err?.message ?? response.statusText,
        err?.fields,
      );
    }
    return payload as Resource;
  },
  deleteResource: (courseId: string, resourceId: string) =>
    request<void>(`/courses/${courseId}/resources/${resourceId}`, { method: 'DELETE' }),
  enrol: (courseId: string, input: { email: string; role: 'teacher' | 'student' }) =>
    request<Enrolment>(`/courses/${courseId}/enrolments`, { method: 'POST', body: input }),
  unenrol: (courseId: string, userId: string) =>
    request<void>(`/courses/${courseId}/enrolments/${userId}`, { method: 'DELETE' }),
  listAnnouncements: (courseId: string) =>
    request<{ announcements: Announcement[] }>(`/courses/${courseId}/announcements`),
  createAnnouncement: (courseId: string, input: { title: string; body: string }) =>
    request<Announcement>(`/courses/${courseId}/announcements`, { method: 'POST', body: input }),
  updateAnnouncement: (id: string, input: { title?: string; body?: string }) =>
    request<Announcement>(`/announcements/${id}`, { method: 'PATCH', body: input }),
  deleteAnnouncement: (id: string) => request<void>(`/announcements/${id}`, { method: 'DELETE' }),
  listAssignments: (courseId: string) =>
    request<{ assignments: Assignment[] }>(`/courses/${courseId}/assignments`),
  createAssignment: (
    courseId: string,
    input: { title: string; description: string; due_at: string; max_score: number },
  ) => request<Assignment>(`/courses/${courseId}/assignments`, { method: 'POST', body: input }),
  getAssignment: (id: string) => request<AssignmentDetail>(`/assignments/${id}`),
  updateAssignment: (
    id: string,
    input: { title?: string; description?: string; due_at?: string; max_score?: number },
  ) => request<Assignment>(`/assignments/${id}`, { method: 'PATCH', body: input }),
  deleteAssignment: (id: string) => request<void>(`/assignments/${id}`, { method: 'DELETE' }),
  submitAssignment: (id: string, input: { content: string }) =>
    request<Submission>(`/assignments/${id}/submission`, { method: 'PUT', body: input }),
  gradeSubmission: (
    assignmentId: string,
    userId: string,
    input: { grade: number; feedback: string },
  ) =>
    request<Submission>(`/assignments/${assignmentId}/submissions/${userId}/grade`, {
      method: 'POST',
      body: input,
    }),
  listQuestions: (courseId: string) =>
    request<{ questions: Question[] }>(`/courses/${courseId}/questions`),
  createQuestion: (courseId: string, input: QuestionInput) =>
    request<Question>(`/courses/${courseId}/questions`, { method: 'POST', body: input }),
  updateQuestion: (id: string, input: QuestionInput) =>
    request<Question>(`/questions/${id}`, { method: 'PUT', body: input }),
  deleteQuestion: (id: string) => request<void>(`/questions/${id}`, { method: 'DELETE' }),
  uploadQuestionAttachment: async (questionId: string, file: File): Promise<QuestionAttachment> => {
    const formData = new FormData();
    formData.append('file', file);
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (csrfToken) {
      headers['X-CSRF-Token'] = csrfToken;
    }
    let response: Response;
    try {
      response = await fetch(`/api/v1/questions/${questionId}/attachment`, {
        method: 'POST',
        headers,
        credentials: 'same-origin',
        body: formData,
      });
    } catch {
      throw new ApiError(0, 'network_error', 'Cannot reach the server');
    }
    const text = await response.text();
    let payload: unknown;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = undefined;
      }
    }
    if (!response.ok) {
      const envelope = payload as
        | { error?: { code?: string; message?: string; fields?: Record<string, string> } }
        | undefined;
      const err = envelope?.error;
      if (response.status === 401 && unauthorizedHandler) unauthorizedHandler();
      throw new ApiError(
        response.status,
        err?.code ?? 'http_error',
        err?.message ?? response.statusText,
        err?.fields,
      );
    }
    return payload as QuestionAttachment;
  },
  deleteQuestionAttachment: (questionId: string) =>
    request<void>(`/questions/${questionId}/attachment`, { method: 'DELETE' }),
  questionAttachmentUrl: (questionId: string, version = '') =>
    `/api/v1/questions/${questionId}/attachment${version ? `?v=${encodeURIComponent(version)}` : ''}`,
  listQuizzes: (courseId: string) => request<{ quizzes: Quiz[] }>(`/courses/${courseId}/quizzes`),
  createQuiz: (
    courseId: string,
    input: {
      title: string;
      description: string;
      due_at: string;
      max_attempts: number;
      review_mode?: 'immediate' | 'after_close' | 'never';
      pass_score?: number;
    },
  ) => request<Quiz>(`/courses/${courseId}/quizzes`, { method: 'POST', body: input }),
  getQuiz: (id: string) => request<QuizDetail>(`/quizzes/${id}`),
  updateQuiz: (
    id: string,
    input: {
      title?: string;
      description?: string;
      due_at?: string;
      max_attempts?: number;
      review_mode?: 'immediate' | 'after_close' | 'never';
      pass_score?: number;
    },
  ) => request<Quiz>(`/quizzes/${id}`, { method: 'PATCH', body: input }),
  deleteQuiz: (id: string) => request<void>(`/quizzes/${id}`, { method: 'DELETE' }),
  setQuizQuestions: (id: string, questionIds: string[]) =>
    request<QuizDetail>(`/quizzes/${id}/questions`, {
      method: 'PUT',
      body: { question_ids: questionIds },
    }),
  submitAttempt: (quizId: string, answers: Record<string, string[]>) =>
    request<Attempt>(`/quizzes/${quizId}/attempts`, { method: 'POST', body: { answers } }),
  listAttempts: (quizId: string) => request<{ attempts: Attempt[] }>(`/quizzes/${quizId}/attempts`),
  getAttempt: (attemptId: string) => request<Attempt>(`/quiz-attempts/${attemptId}`),
  uploadSubmissionFile: async (assignmentId: string, file: File): Promise<SubmissionFile> => {
    const formData = new FormData();
    formData.append('file', file);
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (csrfToken) {
      headers['X-CSRF-Token'] = csrfToken;
    }
    let response: Response;
    try {
      response = await fetch(`/api/v1/assignments/${assignmentId}/submission/files`, {
        method: 'POST',
        headers,
        credentials: 'same-origin',
        body: formData,
      });
    } catch {
      throw new ApiError(0, 'network_error', 'Cannot reach the server');
    }
    const text = await response.text();
    let payload: unknown;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = undefined;
      }
    }
    if (!response.ok) {
      const envelope = payload as
        | { error?: { code?: string; message?: string; fields?: Record<string, string> } }
        | undefined;
      const err = envelope?.error;
      if (response.status === 401 && unauthorizedHandler) unauthorizedHandler();
      throw new ApiError(
        response.status,
        err?.code ?? 'http_error',
        err?.message ?? response.statusText,
        err?.fields,
      );
    }
    return payload as SubmissionFile;
  },
  deleteSubmissionFile: (assignmentId: string, fileId: string) =>
    request<void>(`/assignments/${assignmentId}/submission/files/${fileId}`, { method: 'DELETE' }),
  getGradebook: (courseId: string) => request<Gradebook>(`/courses/${courseId}/gradebook`),
  createGradeItem: (courseId: string, input: { title: string; max_score: number }) =>
    request<GradeItem>(`/courses/${courseId}/gradebook/items`, { method: 'POST', body: input }),
  updateGradeItem: (itemId: string, input: { title?: string; max_score?: number }) =>
    request<GradeItem>(`/gradebook/items/${itemId}`, { method: 'PATCH', body: input }),
  deleteGradeItem: (itemId: string) =>
    request<void>(`/gradebook/items/${itemId}`, { method: 'DELETE' }),
  createGradeCategory: (courseId: string, input: { title: string; weight: number }) =>
    request<GradeCategory>(`/courses/${courseId}/gradebook/categories`, {
      method: 'POST',
      body: input,
    }),
  updateGradeCategory: (id: string, input: { title?: string; weight?: number }) =>
    request<GradeCategory>(`/gradebook/categories/${id}`, { method: 'PATCH', body: input }),
  deleteGradeCategory: (id: string) =>
    request<void>(`/gradebook/categories/${id}`, { method: 'DELETE' }),
  setGradeCategoryItems: (id: string, itemKeys: string[]) =>
    request<GradeCategory>(`/gradebook/categories/${id}/items`, {
      method: 'PUT',
      body: { item_keys: itemKeys },
    }),
  setManualGrade: (itemId: string, userId: string, input: { grade: number; feedback: string }) =>
    request<ManualGrade>(`/gradebook/items/${itemId}/grades/${userId}`, {
      method: 'PUT',
      body: input,
    }),
  listMembers: () => request<{ members: OrgMember[] }>('/admin/members'),
  updateMemberRole: (userId: string, role: OrgRole) =>
    request<OrgMember>(`/admin/members/${userId}`, { method: 'PATCH', body: { role } }),
  listInvitations: () => request<{ invitations: Invitation[] }>('/admin/invitations'),
  createInvitation: (email: string, role: OrgRole) =>
    request<Invitation>('/admin/invitations', { method: 'POST', body: { email, role } }),
  revokeInvitation: (id: string) => request<void>(`/admin/invitations/${id}`, { method: 'DELETE' }),
  listAuditEvents: (limit: number, offset: number) =>
    request<AuditEventsResponse>(`/audit/events?limit=${limit}&offset=${offset}`),
  listAdminJobs: () => request<JobsResponse>('/admin/jobs?limit=50'),
  listWebhooks: () => request<{ webhooks: Webhook[] }>('/admin/webhooks'),
  createWebhook: (input: { url: string; description: string; events: string[] }) =>
    request<Webhook>('/admin/webhooks', { method: 'POST', body: input }),
  updateWebhook: (
    id: string,
    input: { enabled?: boolean; description?: string; events?: string[] },
  ) => request<Webhook>(`/admin/webhooks/${id}`, { method: 'PATCH', body: input }),
  deleteWebhook: (id: string) => request<void>(`/admin/webhooks/${id}`, { method: 'DELETE' }),
  listWebhookDeliveries: (limit = 50) =>
    request<{ deliveries: WebhookDelivery[] }>(`/admin/webhooks/deliveries?limit=${limit}`),
  listNotifications: (limit = 50) =>
    request<{ notifications: AppNotification[]; unread: number }>(`/notifications?limit=${limit}`),
  unreadNotificationCount: () => request<{ count: number }>('/notifications/unread-count'),
  markNotificationRead: (id: string) =>
    request<void>(`/notifications/${id}/read`, { method: 'POST' }),
  markAllNotificationsRead: () => request<void>('/notifications/read-all', { method: 'POST' }),
  deleteNotification: (id: string) => request<void>(`/notifications/${id}`, { method: 'DELETE' }),
  notificationPreferences: () => request<NotificationPreferences>('/notifications/preferences'),
  updateNotificationPreferences: (emailEnabled: boolean) =>
    request<NotificationPreferences>('/notifications/preferences', {
      method: 'PUT',
      body: { email_enabled: emailEnabled },
    }),
  getCourseReport: (courseId: string) => request<CourseReport>(`/courses/${courseId}/report`),
  courseReportCsvUrl: (courseId: string) => `/api/v1/courses/${courseId}/report.csv`,
  getCompletion: (courseId: string) => request<CompletionReport>(`/courses/${courseId}/completion`),
  getCompletionSettings: (courseId: string) =>
    request<CompletionSettings>(`/courses/${courseId}/completion/settings`),
  updateCompletionSettings: (courseId: string, input: CompletionSettings) =>
    request<CompletionSettings>(`/courses/${courseId}/completion/settings`, {
      method: 'PUT',
      body: input,
    }),
  listCourseFiles: (courseId: string) =>
    request<{ files: CourseFile[] }>(`/courses/${courseId}/files`),
  uploadCourseFile: async (
    courseId: string,
    input: { title: string; description: string; file: File },
  ): Promise<CourseFile> => {
    const formData = new FormData();
    formData.append('title', input.title);
    formData.append('description', input.description);
    formData.append('file', input.file);
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (csrfToken) {
      headers['X-CSRF-Token'] = csrfToken;
    }
    let response: Response;
    try {
      response = await fetch(`/api/v1/courses/${courseId}/files`, {
        method: 'POST',
        headers,
        credentials: 'same-origin',
        body: formData,
      });
    } catch {
      throw new ApiError(0, 'network_error', 'Cannot reach the server');
    }
    const text = await response.text();
    let payload: unknown;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = undefined;
      }
    }
    if (!response.ok) {
      const envelope = payload as
        | { error?: { code?: string; message?: string; fields?: Record<string, string> } }
        | undefined;
      const err = envelope?.error;
      if (response.status === 401 && unauthorizedHandler) unauthorizedHandler();
      throw new ApiError(
        response.status,
        err?.code ?? 'http_error',
        err?.message ?? response.statusText,
        err?.fields,
      );
    }
    return payload as CourseFile;
  },
  deleteCourseFile: (id: string) => request<void>(`/files/${id}`, { method: 'DELETE' }),
  courseFileDownloadUrl: (id: string) => `/api/v1/files/${id}/download`,
  listScorm: (courseId: string) =>
    request<{ packages: ScormPackage[] }>(`/courses/${courseId}/scorm`),
  uploadScorm: async (courseId: string, title: string, file: File): Promise<ScormPackage> => {
    const formData = new FormData();
    formData.append('title', title);
    formData.append('file', file);
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (csrfToken) {
      headers['X-CSRF-Token'] = csrfToken;
    }
    let response: Response;
    try {
      response = await fetch(`/api/v1/courses/${courseId}/scorm`, {
        method: 'POST',
        headers,
        credentials: 'same-origin',
        body: formData,
      });
    } catch {
      throw new ApiError(0, 'network_error', 'Cannot reach the server');
    }
    const text = await response.text();
    let payload: unknown;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = undefined;
      }
    }
    if (!response.ok) {
      const envelope = payload as
        | { error?: { code?: string; message?: string; fields?: Record<string, string> } }
        | undefined;
      const err = envelope?.error;
      if (response.status === 401 && unauthorizedHandler) unauthorizedHandler();
      throw new ApiError(
        response.status,
        err?.code ?? 'http_error',
        err?.message ?? response.statusText,
        err?.fields,
      );
    }
    return payload as ScormPackage;
  },
  deleteScorm: (id: string) => request<void>(`/scorm/${id}`, { method: 'DELETE' }),
  scormLaunchUrl: (id: string, itemId?: string) =>
    `/api/v1/scorm/${id}/launch${itemId ? `?item=${encodeURIComponent(itemId)}` : ''}`,
  getScormAttempt: (id: string) => request<ScormAttempt>(`/scorm/${id}/attempt`),
  saveScormAttempt: (id: string, input: { status: string; score: number; max_score: number }) =>
    request<ScormAttempt>(`/scorm/${id}/attempt`, { method: 'POST', body: input }),
  getScormItemAttempt: (id: string, itemId: string) =>
    request<ScormItemAttempt>(`/scorm/${id}/items/${encodeURIComponent(itemId)}/attempt`),
  saveScormItemAttempt: (id: string, itemId: string, input: ScormItemAttemptInput) =>
    request<ScormItemAttempt>(`/scorm/${id}/items/${encodeURIComponent(itemId)}/attempt`, {
      method: 'POST',
      body: input,
    }),
  listLtiTools: () => request<{ tools: LtiTool[] }>('/admin/lti-tools'),
  createLtiTool: (input: LtiToolInput) =>
    request<LtiTool>('/admin/lti-tools', { method: 'POST', body: input }),
  deleteLtiTool: (id: string) => request<void>(`/admin/lti-tools/${id}`, { method: 'DELETE' }),
  listAvailableLtiTools: () => request<{ tools: LtiTool[] }>('/lti/tools'),
  ltiLaunchUrl: (toolId: string, courseId: string) =>
    `/api/v1/lti/tools/${toolId}/launch?course_id=${encodeURIComponent(courseId)}`,
  ltiDeepLinkStartUrl: (toolId: string, courseId: string) =>
    `/api/v1/lti/tools/${toolId}/deep-link?course_id=${encodeURIComponent(courseId)}`,
  ltiDeepLinkLaunchUrl: (id: string) => `/api/v1/lti/deep-links/${id}/launch`,
  listLtiDeepLinks: (courseId: string) =>
    request<{ deep_links: LtiDeepLink[] }>(`/courses/${courseId}/lti/deep-links`),
  adminBackupUrl: '/api/v1/admin/backup',
  listPlugins: () => request<{ plugins: PluginInfo[] }>('/plugins'),
  search: (query: string, limit = 20) =>
    request<SearchResponse>(`/search?q=${encodeURIComponent(query)}&limit=${limit}`),
  getDashboardWidgets: () => request<{ widgets: PluginWidget[] }>('/widgets/dashboard'),
  getAdminWidgets: (lang?: string) =>
    request<{ widgets: PluginWidget[] }>(
      '/widgets/admin',
      lang ? { headers: { 'Accept-Language': lang } } : {},
    ),
  getCourseWidgets: (courseId: string) =>
    request<{ widgets: PluginWidget[] }>(`/courses/${courseId}/widgets`),
  reloadPlugins: () =>
    request<{ plugins: PluginInfo[] }>('/admin/plugins/reload', { method: 'POST' }),
  getPluginSettings: (id: string) => request<PluginSettings>(`/admin/plugins/${id}/settings`),
  updatePluginSettings: (id: string, values: Record<string, unknown>) =>
    request<PluginSettings>(`/admin/plugins/${id}/settings`, {
      method: 'PUT',
      body: { values },
    }),
  health: async (): Promise<{ status: string; version: string }> => {
    let response: Response;
    try {
      response = await fetch('/healthz', {
        credentials: 'same-origin',
        headers: { Accept: 'application/json' },
      });
    } catch {
      throw new ApiError(0, 'network_error', 'Cannot reach the server');
    }
    if (!response.ok) {
      throw new ApiError(response.status, 'unavailable', 'Server unavailable');
    }
    return (await response.json()) as { status: string; version: string };
  },
  listCohorts: () => request<{ cohorts: Cohort[] }>('/cohorts'),
  createCohort: (input: { name: string; description: string }) =>
    request<Cohort>('/cohorts', { method: 'POST', body: input }),
  updateCohort: (id: string, input: { name?: string; description?: string }) =>
    request<Cohort>(`/cohorts/${id}`, { method: 'PATCH', body: input }),
  deleteCohort: (id: string) => request<void>(`/cohorts/${id}`, { method: 'DELETE' }),
  setCohortMembers: (id: string, userIds: string[]) =>
    request<Cohort>(`/cohorts/${id}/members`, { method: 'PUT', body: { user_ids: userIds } }),
  enrolCohort: (courseId: string, input: { cohort_id: string; role: 'teacher' | 'student' }) =>
    request<{ total: number; enrolled: number; updated: number; skipped: number }>(
      `/courses/${courseId}/enrolments/cohort`,
      { method: 'POST', body: input },
    ),
  getGroupRestrictions: (courseId: string, contentType: string, contentId: string) =>
    request<{ group_ids: string[] }>(
      `/courses/${courseId}/group-restrictions?content_type=${encodeURIComponent(contentType)}&content_id=${encodeURIComponent(contentId)}`,
    ),
  setGroupRestrictions: (
    courseId: string,
    contentType: string,
    contentId: string,
    groupIds: string[],
  ) =>
    request<{ group_ids: string[] }>(`/courses/${courseId}/group-restrictions`, {
      method: 'PUT',
      body: { content_type: contentType, content_id: contentId, group_ids: groupIds },
    }),
  listGroups: (courseId: string) =>
    request<{ groups: CourseGroup[] }>(`/courses/${courseId}/groups`),
  createGroup: (courseId: string, input: { name: string; description: string }) =>
    request<CourseGroup>(`/courses/${courseId}/groups`, { method: 'POST', body: input }),
  updateGroup: (id: string, input: { name?: string; description?: string }) =>
    request<CourseGroup>(`/groups/${id}`, { method: 'PATCH', body: input }),
  deleteGroup: (id: string) => request<void>(`/groups/${id}`, { method: 'DELETE' }),
  setGroupMembers: (id: string, userIds: string[]) =>
    request<CourseGroup>(`/groups/${id}/members`, { method: 'PUT', body: { user_ids: userIds } }),
  listForums: (courseId: string) => request<{ forums: Forum[] }>(`/courses/${courseId}/forums`),
  getForum: (id: string) => request<ForumDetail>(`/forums/${id}`),
  createForum: (courseId: string, input: { title: string; description: string }) =>
    request<Forum>(`/courses/${courseId}/forums`, { method: 'POST', body: input }),
  deleteForum: (id: string) => request<void>(`/forums/${id}`, { method: 'DELETE' }),
  createDiscussion: (forumId: string, input: { title: string; body: string }) =>
    request<Discussion>(`/forums/${forumId}/discussions`, { method: 'POST', body: input }),
  getDiscussion: (id: string) => request<DiscussionDetail>(`/discussions/${id}`),
  deleteDiscussion: (id: string) => request<void>(`/discussions/${id}`, { method: 'DELETE' }),
  createPost: (discussionId: string, input: { body: string }) =>
    request<ForumPost>(`/discussions/${discussionId}/posts`, { method: 'POST', body: input }),
  deletePost: (id: string) => request<void>(`/posts/${id}`, { method: 'DELETE' }),
  listCalendar: (courseId: string) =>
    request<{ events: CalendarEvent[] }>(`/courses/${courseId}/calendar`),
  createCalendarEvent: (
    courseId: string,
    input: { title: string; description: string; starts_at: string; ends_at: string },
  ) =>
    request<CalendarEvent>(`/courses/${courseId}/calendar/events`, { method: 'POST', body: input }),
  updateCalendarEvent: (
    id: string,
    input: { title?: string; description?: string; starts_at?: string; ends_at?: string },
  ) => request<CalendarEvent>(`/calendar/events/${id}`, { method: 'PATCH', body: input }),
  deleteCalendarEvent: (id: string) =>
    request<void>(`/calendar/events/${id}`, { method: 'DELETE' }),
};
