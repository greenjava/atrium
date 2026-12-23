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
  user: User;
  csrf_token: string;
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

export type ResourceType = 'page' | 'url';

export interface Resource {
  id: string;
  course_id: string;
  section_id: string;
  type: ResourceType;
  title: string;
  content?: string;
  url?: string;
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
  method?: 'GET' | 'POST' | 'PATCH' | 'DELETE';
  body?: unknown;
  skipUnauthorized?: boolean;
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const method = options.method ?? 'GET';
  const headers: Record<string, string> = { Accept: 'application/json' };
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
  register: (input: { email: string; password: string; display_name: string }) =>
    request<AuthResponse>('/auth/register', { method: 'POST', body: input, skipUnauthorized: true }),
  login: (input: { email: string; password: string }) =>
    request<AuthResponse>('/auth/login', { method: 'POST', body: input, skipUnauthorized: true }),
  logout: () => request<void>('/auth/logout', { method: 'POST' }),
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
    input: { section_id: string; type: ResourceType; title: string; content?: string; url?: string },
  ) => request<Resource>(`/courses/${courseId}/resources`, { method: 'POST', body: input }),
  deleteResource: (courseId: string, resourceId: string) =>
    request<void>(`/courses/${courseId}/resources/${resourceId}`, { method: 'DELETE' }),
  enrol: (courseId: string, input: { email: string; role: 'teacher' | 'student' }) =>
    request<Enrolment>(`/courses/${courseId}/enrolments`, { method: 'POST', body: input }),
  unenrol: (courseId: string, userId: string) =>
    request<void>(`/courses/${courseId}/enrolments/${userId}`, { method: 'DELETE' }),
};
