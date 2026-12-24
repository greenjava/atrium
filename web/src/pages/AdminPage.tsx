import { type FormEvent, useCallback, useEffect, useState } from 'react';
import {
  type ApiError,
  type AuditEventsResponse,
  api,
  type Cohort,
  type Invitation,
  type JobsResponse,
  type LtiTool,
  type MetaResponse,
  type OrgMember,
  type OrgRole,
  type PluginInfo,
  type PluginSettings,
  type PluginWidget,
  type Webhook,
  type WebhookDelivery,
} from '../api';
import { ErrorMessage } from '../components/ErrorMessage';
import { PluginSettingsForm } from '../components/PluginSettingsForm';
import { PluginWidgets } from '../components/PluginWidgets';
import { useI18n } from '../i18n';

const AUDIT_PAGE_SIZE = 20;

export function AdminPage() {
  const { t, lang } = useI18n();
  const [members, setMembers] = useState<OrgMember[] | null>(null);
  const [invitations, setInvitations] = useState<Invitation[] | null>(null);
  const [cohorts, setCohorts] = useState<Cohort[]>([]);
  const [cohortName, setCohortName] = useState('');
  const [cohortDescription, setCohortDescription] = useState('');
  const [editingCohortId, setEditingCohortId] = useState<string | null>(null);
  const [cohortDraftMembers, setCohortDraftMembers] = useState<string[]>([]);
  const [inviteEmail, setInviteEmail] = useState('');
  const [inviteRole, setInviteRole] = useState<OrgRole>('student');
  const [audit, setAudit] = useState<AuditEventsResponse | null>(null);
  const [plugins, setPlugins] = useState<PluginInfo[] | null>(null);
  const [pluginSettings, setPluginSettings] = useState<Record<string, PluginSettings>>({});
  const [adminWidgets, setAdminWidgets] = useState<PluginWidget[]>([]);
  const [meta, setMeta] = useState<MetaResponse | null>(null);
  const [jobs, setJobs] = useState<JobsResponse | null>(null);
  const [ltiTools, setLtiTools] = useState<LtiTool[] | null>(null);
  const [ltiName, setLtiName] = useState('');
  const [ltiClientId, setLtiClientId] = useState('');
  const [ltiDeploymentId, setLtiDeploymentId] = useState('');
  const [ltiInitiateUrl, setLtiInitiateUrl] = useState('');
  const [ltiLaunchUrl, setLtiLaunchUrl] = useState('');
  const [ltiJwksUrl, setLtiJwksUrl] = useState('');
  const [webhooks, setWebhooks] = useState<Webhook[] | null>(null);
  const [deliveries, setDeliveries] = useState<WebhookDelivery[] | null>(null);
  const [webhookUrl, setWebhookUrl] = useState('');
  const [webhookDescription, setWebhookDescription] = useState('');
  const [webhookEvents, setWebhookEvents] = useState('*');
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);
  const [health, setHealth] = useState<{ status: string; version: string } | null>(null);
  const [auditPage, setAuditPage] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);

  const load = useCallback(async () => {
    try {
      const [
        memberData,
        invitationData,
        cohortData,
        auditData,
        pluginData,
        metaData,
        healthData,
        jobsData,
        ltiData,
        webhookData,
        deliveryData,
      ] = await Promise.all([
        api.listMembers(),
        api.listInvitations(),
        api.listCohorts(),
        api.listAuditEvents(AUDIT_PAGE_SIZE, auditPage * AUDIT_PAGE_SIZE),
        api.listPlugins(),
        api.meta(),
        api.health(),
        api.listAdminJobs(),
        api.listLtiTools(),
        api.listWebhooks(),
        api.listWebhookDeliveries(),
      ]);
      setMembers(memberData.members);
      setInvitations(invitationData.invitations);
      setCohorts(cohortData.cohorts);
      setAudit(auditData);
      setPlugins(pluginData.plugins);
      const configurable = pluginData.plugins.filter(
        (plugin) => plugin.status === 'loaded' && (plugin.settings?.length ?? 0) > 0,
      );
      const settingsViews = await Promise.all(
        configurable.map((plugin) => api.getPluginSettings(plugin.id)),
      );
      setPluginSettings(Object.fromEntries(settingsViews.map((view) => [view.plugin_id, view])));
      setMeta(metaData);
      setHealth(healthData);
      setJobs(jobsData);
      setLtiTools(ltiData.tools);
      setWebhooks(webhookData.webhooks);
      setDeliveries(deliveryData.deliveries);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    }
  }, [auditPage, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const loadAdminWidgets = useCallback(async () => {
    try {
      const data = await api.getAdminWidgets(lang);
      setAdminWidgets(data.widgets);
    } catch {
      setAdminWidgets([]);
    }
  }, [lang]);

  useEffect(() => {
    void loadAdminWidgets();
  }, [loadAdminWidgets]);

  const reloadPlugins = async () => {
    setBusy(true);
    setError(null);
    try {
      await api.reloadPlugins();
      await Promise.all([load(), loadAdminWidgets()]);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const formatDate = (iso: string) => {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'short' }).format(date);
  };

  const changeRole = async (member: OrgMember, role: OrgRole) => {
    setBusy(true);
    setError(null);
    try {
      await api.updateMemberRole(member.user_id, role);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const invite = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.createInvitation(inviteEmail, inviteRole);
      setInviteEmail('');
      setInviteRole('student');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const revokeInvitation = async (invitationId: string) => {
    if (!window.confirm(t('admin.revokeConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.revokeInvitation(invitationId);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const createCohort = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.createCohort({ name: cohortName, description: cohortDescription });
      setCohortName('');
      setCohortDescription('');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const removeCohort = async (cohortId: string) => {
    if (!window.confirm(t('admin.deleteCohortConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteCohort(cohortId);
      if (editingCohortId === cohortId) setEditingCohortId(null);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const toggleCohortMember = (userId: string, checked: boolean) => {
    setCohortDraftMembers((current) =>
      checked
        ? current.includes(userId)
          ? current
          : [...current, userId]
        : current.filter((id) => id !== userId),
    );
  };

  const saveCohortMembers = async (cohortId: string) => {
    setBusy(true);
    setError(null);
    try {
      await api.setCohortMembers(cohortId, cohortDraftMembers);
      setEditingCohortId(null);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const createLtiTool = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.createLtiTool({
        name: ltiName,
        client_id: ltiClientId,
        deployment_id: ltiDeploymentId,
        initiate_login_url: ltiInitiateUrl,
        launch_url: ltiLaunchUrl,
        jwks_url: ltiJwksUrl,
      });
      setLtiName('');
      setLtiClientId('');
      setLtiDeploymentId('');
      setLtiInitiateUrl('');
      setLtiLaunchUrl('');
      setLtiJwksUrl('');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const deleteLtiTool = async (toolId: string) => {
    if (!window.confirm(t('admin.ltiDeleteConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteLtiTool(toolId);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const createWebhook = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    setCreatedSecret(null);
    try {
      const events = webhookEvents
        .split(',')
        .map((value) => value.trim())
        .filter(Boolean);
      const created = await api.createWebhook({
        url: webhookUrl,
        description: webhookDescription,
        events,
      });
      setCreatedSecret(created.secret ?? null);
      setWebhookUrl('');
      setWebhookDescription('');
      setWebhookEvents('*');
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const toggleWebhook = async (webhook: Webhook) => {
    setBusy(true);
    setError(null);
    try {
      await api.updateWebhook(webhook.id, { enabled: !webhook.enabled });
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const deleteWebhook = async (webhookId: string) => {
    if (!window.confirm(t('admin.webhookDeleteConfirm'))) return;
    setBusy(true);
    setError(null);
    try {
      await api.deleteWebhook(webhookId);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(t('common.error')));
    } finally {
      setBusy(false);
    }
  };

  const pageStart = audit ? audit.offset : 0;
  const pageEnd = audit ? Math.min(audit.offset + audit.events.length, audit.total) : 0;
  const hasNext = audit ? audit.offset + AUDIT_PAGE_SIZE < audit.total : false;

  return (
    <div className="stack-lg">
      <div className="page-header">
        <div>
          <h1>{t('admin.title')}</h1>
        </div>
      </div>
      <ErrorMessage error={error} />

      <PluginWidgets widgets={adminWidgets} />

      <section className="card stack" aria-labelledby="admin-system-heading">
        <h2 id="admin-system-heading">{t('admin.system')}</h2>
        <div className="badges">
          <span className="badge">
            {t('admin.health')}:{' '}
            {health?.status === 'ok' ? t('admin.healthOk') : t('admin.healthUnavailable')}
          </span>
          <span className="badge">
            {t('admin.version')}: {meta?.version ?? health?.version ?? '—'}
          </span>
        </div>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>{t('admin.moduleId')}</th>
                <th>{t('admin.moduleVersion')}</th>
                <th>{t('admin.moduleDescription')}</th>
              </tr>
            </thead>
            <tbody>
              {(meta?.modules ?? []).map((mod) => (
                <tr key={mod.id}>
                  <td>
                    <code>{mod.id}</code>
                  </td>
                  <td>{mod.version}</td>
                  <td>{mod.description}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card stack" aria-labelledby="admin-members-heading">
        <h2 id="admin-members-heading">{t('admin.members')}</h2>
        {members !== null && members.length === 0 && (
          <p className="muted">{t('admin.noMembers')}</p>
        )}
        {members !== null && members.length > 0 && (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.name')}</th>
                  <th>{t('admin.email')}</th>
                  <th>{t('admin.role')}</th>
                  <th>{t('admin.joined')}</th>
                </tr>
              </thead>
              <tbody>
                {members.map((member) => (
                  <tr key={member.user_id}>
                    <td>{member.display_name || member.user_id}</td>
                    <td>{member.email}</td>
                    <td>
                      <select
                        aria-label={t('admin.role')}
                        value={member.role}
                        disabled={busy}
                        onChange={(event) => void changeRole(member, event.target.value as OrgRole)}
                      >
                        <option value="owner">{t('roles.owner')}</option>
                        <option value="teacher">{t('roles.teacher')}</option>
                        <option value="student">{t('roles.student')}</option>
                      </select>
                    </td>
                    <td>{formatDate(member.joined_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card stack" aria-labelledby="admin-invitations-heading">
        <h2 id="admin-invitations-heading">{t('admin.invitations')}</h2>
        <form className="form form-inline" onSubmit={invite}>
          <label className="field">
            <span>{t('admin.inviteEmail')}</span>
            <input
              required
              type="email"
              value={inviteEmail}
              onChange={(event) => setInviteEmail(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.inviteRole')}</span>
            <select
              value={inviteRole}
              onChange={(event) => setInviteRole(event.target.value as OrgRole)}
            >
              <option value="student">{t('roles.student')}</option>
              <option value="teacher">{t('roles.teacher')}</option>
              <option value="owner">{t('roles.owner')}</option>
            </select>
          </label>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {t('admin.inviteSubmit')}
            </button>
          </div>
        </form>
        {invitations !== null && invitations.length === 0 && (
          <p className="muted">{t('admin.invitationsEmpty')}</p>
        )}
        {invitations !== null && invitations.length > 0 && (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.inviteEmail')}</th>
                  <th>{t('admin.role')}</th>
                  <th>{t('admin.invitationCreated')}</th>
                  <th>{t('admin.status')}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {invitations.map((inv) => {
                  const accepted = Boolean(inv.accepted_at);
                  return (
                    <tr key={inv.id}>
                      <td>{inv.email}</td>
                      <td>{t(`roles.${inv.role}`)}</td>
                      <td>{formatDate(inv.created_at)}</td>
                      <td>
                        <span className={accepted ? 'badge badge-accent' : 'badge'}>
                          {accepted ? t('admin.invitationAccepted') : t('admin.invitationPending')}
                        </span>
                      </td>
                      <td>
                        {!accepted && (
                          <button
                            type="button"
                            className="btn btn-small btn-ghost"
                            disabled={busy}
                            onClick={() => void revokeInvitation(inv.id)}
                          >
                            {t('admin.revoke')}
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card stack" aria-labelledby="admin-cohorts-heading">
        <h2 id="admin-cohorts-heading">{t('admin.cohorts')}</h2>
        <form className="form form-inline" onSubmit={createCohort}>
          <label className="field">
            <span>{t('admin.cohortName')}</span>
            <input
              required
              maxLength={150}
              value={cohortName}
              onChange={(event) => setCohortName(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.cohortDescription')}</span>
            <input
              maxLength={1000}
              value={cohortDescription}
              onChange={(event) => setCohortDescription(event.target.value)}
            />
          </label>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {t('admin.cohortCreate')}
            </button>
          </div>
        </form>
        {cohorts.length === 0 && <p className="muted">{t('admin.cohortEmpty')}</p>}
        {cohorts.map((cohort) => (
          <article key={cohort.id} className="resource-item stack">
            <div className="assignment-head">
              <div>
                <strong>{cohort.name}</strong>
                {cohort.description && <span className="muted"> · {cohort.description}</span>}
                <p className="metadata">
                  {t('admin.cohortMembers')}: {cohort.member_count}
                </p>
              </div>
              <div className="form-actions">
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  disabled={busy}
                  onClick={() => {
                    setEditingCohortId(editingCohortId === cohort.id ? null : cohort.id);
                    setCohortDraftMembers(cohort.member_ids ?? []);
                  }}
                >
                  {t('admin.editMembers')}
                </button>
                <button
                  type="button"
                  className="btn btn-small btn-ghost"
                  disabled={busy}
                  onClick={() => void removeCohort(cohort.id)}
                >
                  {t('admin.delete')}
                </button>
              </div>
            </div>
            {!cohort.member_ids || cohort.member_ids.length === 0 ? (
              <p className="muted">—</p>
            ) : (
              <p className="metadata">
                {(cohort.member_ids ?? [])
                  .map((id) => {
                    const member = (members ?? []).find((m) => m.user_id === id);
                    return member ? member.email : id;
                  })
                  .join(', ')}
              </p>
            )}
            {editingCohortId === cohort.id && (
              <div className="stack">
                {(members ?? []).map((member) => (
                  <label key={member.user_id} className="checkbox-field">
                    <input
                      type="checkbox"
                      checked={cohortDraftMembers.includes(member.user_id)}
                      onChange={(event) => toggleCohortMember(member.user_id, event.target.checked)}
                    />
                    <span>
                      {member.display_name || member.email} ({member.email})
                    </span>
                  </label>
                ))}
                <div className="form-actions">
                  <button
                    type="button"
                    className="btn btn-small btn-primary"
                    disabled={busy}
                    onClick={() => void saveCohortMembers(cohort.id)}
                  >
                    {t('admin.saveMembers')}
                  </button>
                </div>
              </div>
            )}
          </article>
        ))}
      </section>

      <section className="card stack" aria-labelledby="admin-audit-heading">
        <div className="assignment-head">
          <h2 id="admin-audit-heading">{t('admin.audit')}</h2>
          {audit && (
            <span className="muted">
              {t('admin.pageInfo', { from: pageStart + 1, to: pageEnd, total: audit.total })}
            </span>
          )}
        </div>
        {audit !== null && audit.events.length === 0 && (
          <p className="muted">{t('admin.auditEmpty')}</p>
        )}
        {audit !== null && audit.events.length > 0 && (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.time')}</th>
                  <th>{t('admin.action')}</th>
                  <th>{t('admin.actor')}</th>
                  <th>{t('admin.target')}</th>
                  <th>{t('admin.details')}</th>
                </tr>
              </thead>
              <tbody>
                {audit.events.map((event) => (
                  <tr key={event.id}>
                    <td>{formatDate(event.created_at)}</td>
                    <td>
                      <code>{event.action}</code>
                    </td>
                    <td>
                      <code>{event.actor_id}</code>
                    </td>
                    <td>
                      {event.target_type}: <code>{event.target_id}</code>
                    </td>
                    <td>
                      <code>{JSON.stringify(event.metadata ?? {})}</code>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <div className="form-actions">
          <button
            type="button"
            className="btn btn-small btn-ghost"
            disabled={auditPage === 0 || busy}
            onClick={() => setAuditPage((page) => Math.max(0, page - 1))}
          >
            {t('admin.previous')}
          </button>
          <button
            type="button"
            className="btn btn-small btn-ghost"
            disabled={!hasNext || busy}
            onClick={() => setAuditPage((page) => page + 1)}
          >
            {t('admin.next')}
          </button>
        </div>
      </section>

      <section className="card stack" aria-labelledby="admin-backup-heading">
        <h2 id="admin-backup-heading">{t('admin.backup')}</h2>
        <p className="muted">{t('admin.backupHint')}</p>
        <div className="form-actions">
          <a href={api.adminBackupUrl} className="btn btn-primary" download>
            {t('admin.backupDownload')}
          </a>
        </div>
      </section>

      <section className="card stack" aria-labelledby="admin-jobs-heading">
        <h2 id="admin-jobs-heading">{t('admin.jobs')}</h2>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>{t('admin.jobType')}</th>
                <th>{t('admin.jobInterval')}</th>
                <th>{t('admin.jobNextRun')}</th>
                <th>{t('admin.jobLastRun')}</th>
              </tr>
            </thead>
            <tbody>
              {(jobs?.schedules ?? []).map((schedule) => (
                <tr key={schedule.id}>
                  <td>
                    <code>{schedule.type}</code>
                  </td>
                  <td>{Math.round(schedule.interval_seconds / 60)} min</td>
                  <td>{formatDate(schedule.next_run_at)}</td>
                  <td>{schedule.last_run_at ? formatDate(schedule.last_run_at) : '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <h3>{t('admin.jobRuns')}</h3>
        {jobs !== null && jobs.runs.length === 0 && (
          <p className="muted">{t('admin.jobRunsEmpty')}</p>
        )}
        {jobs !== null && jobs.runs.length > 0 && (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.time')}</th>
                  <th>{t('admin.jobType')}</th>
                  <th>{t('admin.status')}</th>
                  <th>{t('admin.details')}</th>
                </tr>
              </thead>
              <tbody>
                {jobs.runs.map((run) => (
                  <tr key={run.id}>
                    <td>{formatDate(run.finished_at)}</td>
                    <td>
                      <code>{run.job_type}</code>
                    </td>
                    <td>
                      <span className={run.status === 'succeeded' ? 'badge badge-accent' : 'badge'}>
                        {run.status}
                      </span>
                    </td>
                    <td>{run.error || '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card stack" aria-labelledby="admin-lti-heading">
        <h2 id="admin-lti-heading">{t('admin.ltiTools')}</h2>
        <p className="muted">{t('admin.ltiHint')}</p>
        {ltiTools !== null && ltiTools.length === 0 && (
          <p className="muted">{t('admin.ltiEmpty')}</p>
        )}
        {ltiTools !== null && ltiTools.length > 0 && (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.name')}</th>
                  <th>{t('admin.ltiClientId')}</th>
                  <th>{t('admin.ltiLaunchUrl')}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {ltiTools.map((tool) => (
                  <tr key={tool.id}>
                    <td>{tool.name}</td>
                    <td>
                      <code>{tool.client_id}</code>
                    </td>
                    <td>
                      <code>{tool.launch_url}</code>
                    </td>
                    <td>
                      <button
                        type="button"
                        className="btn btn-small btn-ghost"
                        disabled={busy}
                        onClick={() => void deleteLtiTool(tool.id)}
                      >
                        {t('common.delete')}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <form className="form form-inline" onSubmit={createLtiTool}>
          <label className="field">
            <span>{t('admin.ltiName')}</span>
            <input
              required
              maxLength={200}
              value={ltiName}
              onChange={(event) => setLtiName(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.ltiClientId')}</span>
            <input
              required
              maxLength={200}
              value={ltiClientId}
              onChange={(event) => setLtiClientId(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.ltiDeploymentId')}</span>
            <input
              maxLength={200}
              value={ltiDeploymentId}
              onChange={(event) => setLtiDeploymentId(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.ltiInitiateUrl')}</span>
            <input
              required
              type="url"
              value={ltiInitiateUrl}
              onChange={(event) => setLtiInitiateUrl(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.ltiLaunchUrl')}</span>
            <input
              required
              type="url"
              value={ltiLaunchUrl}
              onChange={(event) => setLtiLaunchUrl(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.ltiJwksUrl')}</span>
            <input
              type="url"
              value={ltiJwksUrl}
              onChange={(event) => setLtiJwksUrl(event.target.value)}
            />
          </label>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {t('admin.ltiCreate')}
            </button>
          </div>
        </form>
      </section>

      <section className="card stack" aria-labelledby="admin-webhooks-heading">
        <h2 id="admin-webhooks-heading">{t('admin.webhooks')}</h2>
        <p className="muted">{t('admin.webhooksHint')}</p>
        {createdSecret && (
          <p className="alert">
            {t('admin.webhookSecret')}: <code>{createdSecret}</code>
          </p>
        )}
        {webhooks !== null && webhooks.length === 0 && (
          <p className="muted">{t('admin.webhooksEmpty')}</p>
        )}
        {webhooks !== null && webhooks.length > 0 && (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.webhookUrl')}</th>
                  <th>{t('admin.webhookEvents')}</th>
                  <th>{t('admin.status')}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {webhooks.map((webhook) => (
                  <tr key={webhook.id}>
                    <td>
                      <code>{webhook.url}</code>
                      {webhook.description && <div className="muted">{webhook.description}</div>}
                    </td>
                    <td>
                      <code>{webhook.events.join(', ')}</code>
                    </td>
                    <td>
                      <span className={webhook.enabled ? 'badge badge-accent' : 'badge'}>
                        {webhook.enabled ? t('admin.webhookEnabled') : t('admin.webhookDisabled')}
                      </span>
                    </td>
                    <td>
                      <div className="form-actions">
                        <button
                          type="button"
                          className="btn btn-small btn-ghost"
                          disabled={busy}
                          onClick={() => void toggleWebhook(webhook)}
                        >
                          {webhook.enabled ? t('admin.disable') : t('admin.enable')}
                        </button>
                        <button
                          type="button"
                          className="btn btn-small btn-ghost"
                          disabled={busy}
                          onClick={() => void deleteWebhook(webhook.id)}
                        >
                          {t('common.delete')}
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <form className="form form-inline" onSubmit={createWebhook}>
          <label className="field">
            <span>{t('admin.webhookUrl')}</span>
            <input
              required
              type="url"
              value={webhookUrl}
              onChange={(event) => setWebhookUrl(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.webhookDescription')}</span>
            <input
              maxLength={500}
              value={webhookDescription}
              onChange={(event) => setWebhookDescription(event.target.value)}
            />
          </label>
          <label className="field">
            <span>{t('admin.webhookEvents')}</span>
            <input
              required
              value={webhookEvents}
              onChange={(event) => setWebhookEvents(event.target.value)}
            />
          </label>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {t('admin.webhookCreate')}
            </button>
          </div>
        </form>
        <h3>{t('admin.webhookDeliveries')}</h3>
        {deliveries !== null && deliveries.length === 0 && (
          <p className="muted">{t('admin.webhookDeliveriesEmpty')}</p>
        )}
        {deliveries !== null && deliveries.length > 0 && (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>{t('admin.time')}</th>
                  <th>{t('admin.webhookEvents')}</th>
                  <th>{t('admin.status')}</th>
                  <th>{t('admin.webhookAttempts')}</th>
                  <th>{t('admin.details')}</th>
                </tr>
              </thead>
              <tbody>
                {deliveries.map((delivery) => (
                  <tr key={delivery.id}>
                    <td>{formatDate(delivery.created_at)}</td>
                    <td>
                      <code>{delivery.event}</code>
                    </td>
                    <td>
                      <span
                        className={delivery.status === 'succeeded' ? 'badge badge-accent' : 'badge'}
                      >
                        {delivery.status}
                      </span>
                    </td>
                    <td>{delivery.attempts}</td>
                    <td>
                      {delivery.last_error ||
                        (delivery.last_status ? `HTTP ${delivery.last_status}` : '—')}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card stack" aria-labelledby="admin-plugins-heading">
        <div className="assignment-head">
          <h2 id="admin-plugins-heading">{t('admin.plugins')}</h2>
          <button className="btn" type="button" onClick={reloadPlugins} disabled={busy}>
            {t('admin.pluginsReload')}
          </button>
        </div>
        <p className="muted">{t('admin.pluginsHint')}</p>
        {plugins !== null && plugins.length === 0 && (
          <p className="muted">{t('admin.pluginsEmpty')}</p>
        )}
        {(plugins ?? []).map((plugin) => {
          const settings = pluginSettings[plugin.id];
          return (
            <article key={plugin.id} className="resource-item">
              <div className="assignment-head">
                <div>
                  <strong>{plugin.name}</strong>{' '}
                  <span className="muted">
                    {plugin.id} · {plugin.version}
                  </span>
                  {plugin.description && <p className="muted">{plugin.description}</p>}
                </div>
                <div className="form-actions">
                  {plugin.signature && (
                    <span
                      className={
                        plugin.signature.state === 'verified' ? 'badge badge-accent' : 'badge'
                      }
                    >
                      {t('admin.pluginSignature')}:{' '}
                      {t(
                        `admin.pluginSignature_${plugin.signature.state}`,
                        undefined,
                        plugin.signature.state,
                      )}
                      {plugin.signature.key_id ? ` (${plugin.signature.key_id})` : ''}
                    </span>
                  )}
                  <span className={plugin.status === 'loaded' ? 'badge badge-accent' : 'badge'}>
                    {t('admin.status')}: {plugin.status}
                  </span>
                </div>
              </div>
              {plugin.error && <p className="alert alert-error">{plugin.error}</p>}
              <p className="metadata">
                {t('admin.events')}: {(plugin.events ?? []).join(', ') || '—'} ·{' '}
                {t('admin.actions')}:{' '}
                {(plugin.actions ?? []).map((action) => action.name).join(', ') || '—'} ·{' '}
                {t('admin.widgets')}:{' '}
                {(plugin.widgets ?? [])
                  .map((widget) => `${widget.id} (${widget.slot})`)
                  .join(', ') || '—'}
              </p>
              <p className="metadata">
                {t('admin.runtime')}: {plugin.runtime || 'wasm'}
                {plugin.endpoint ? ` · ${plugin.endpoint}` : ''}
              </p>
              {plugin.status === 'loaded' && settings && (
                <details className="stack">
                  <summary>{t('admin.pluginSettings')}</summary>
                  <PluginSettingsForm
                    settings={settings}
                    onSaved={(updated) =>
                      setPluginSettings((current) => ({
                        ...current,
                        [updated.plugin_id]: updated,
                      }))
                    }
                  />
                </details>
              )}
            </article>
          );
        })}
      </section>
    </div>
  );
}
