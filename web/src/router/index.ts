import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { useWorkspaceStore } from '../stores/workspace'

const APP_NAME = 'ReForwarder'
const DEFAULT_TITLE = 'ReForwarder — Self-Hosted Email Forwarding'

const routes = [
  {
    path: '/login',
    name: 'login',
    component: () => import('../views/auth/Login.vue'),
    meta: { guest: true, title: 'Sign in' },
  },
  {
    path: '/register',
    name: 'register',
    component: () => import('../views/auth/Register.vue'),
    meta: { guest: true, title: 'Create an account' },
  },
  {
    path: '/auth/oauth/callback',
    name: 'oauth-callback',
    component: () => import('../views/auth/OAuthCallback.vue'),
    meta: { guest: true, title: 'Signing you in…' },
  },
  {
    path: '/invitations',
    name: 'invitation-accept',
    component: () => import('../views/invitations/InvitationAccept.vue'),
    meta: { title: 'Workspace Invitation' },
  },
  {
    path: '/auth/verify-email',
    name: 'verify-email',
    component: () => import('../views/auth/VerifyEmail.vue'),
    meta: { title: 'Verify email' },
  },
  {
    path: '/auth/forgot-password',
    name: 'forgot-password',
    component: () => import('../views/auth/ForgotPassword.vue'),
    meta: { guest: true, title: 'Forgot password' },
  },
  {
    path: '/auth/reset-password',
    name: 'reset-password',
    component: () => import('../views/auth/ResetPassword.vue'),
    meta: { guest: true, title: 'Reset password' },
  },
  {
    path: '/',
    component: () => import('../layouts/DashboardLayout.vue'),
    meta: { auth: true },
    children: [
      { path: '', name: 'dashboard', component: () => import('../views/dashboard/Dashboard.vue'), meta: { title: 'Dashboard' } },
      // Webmail (OB-5, ADR-005): the mailbox area of the same SPA, same auth.
      // The mailbox route redirects to the first folder once Mailbox.vue knows
      // it; /mail itself is the default mailbox view.
      { path: 'mail', name: 'mail', component: () => import('../views/mail/Mailbox.vue'), meta: { title: 'Mail' } },
      { path: 'mail/folder/:folderId', name: 'mail-folder', component: () => import('../views/mail/Mailbox.vue'), meta: { title: 'Mail' } },
      { path: 'mail/message/:folderId/:uid', name: 'mail-message', component: () => import('../views/mail/MessageView.vue'), meta: { title: 'Message' } },
      { path: 'mail/compose', name: 'mail-compose', component: () => import('../views/mail/Compose.vue'), meta: { title: 'Compose' } },
      { path: 'mail/settings', name: 'mail-settings', component: () => import('../views/mail/MailSettings.vue'), meta: { title: 'Mail Settings' } },
      { path: 'mail/filters', name: 'mail-filters', component: () => import('../views/mail/FilterScripts.vue'), meta: { title: 'Mail Filters' } },
      { path: 'api-keys', name: 'api-keys', component: () => import('../views/apikeys/ApiKeys.vue'), meta: { title: 'API Keys' } },
      { path: 'api-keys/:id', name: 'api-key-detail', component: () => import('../views/apikeys/ApiKeyDetail.vue'), meta: { title: 'API Key' } },
      { path: 'smtp-relay', name: 'smtp-relay', component: () => import('../views/smtp-relay/SmtpCredentials.vue'), meta: { title: 'SMTP Relay' } },
      { path: 'emails', name: 'emails', component: () => import('../views/emails/Emails.vue'), meta: { title: 'Emails' } },
      { path: 'emails/:id', name: 'email-detail', component: () => import('../views/emails/EmailDetail.vue'), meta: { title: 'Email' } },
      { path: 'inbound-emails', name: 'inbound-emails', component: () => import('../views/inbound/InboundEmails.vue'), meta: { title: 'Inbound Emails' } },
      { path: 'inbound-emails/:id', name: 'inbound-email-detail', component: () => import('../views/inbound/InboundEmailDetail.vue'), meta: { title: 'Inbound Email' } },
      { path: 'inbound-quarantine', name: 'inbound-quarantine', component: () => import('../views/inbound/Quarantine.vue'), meta: { title: 'Quarantine' } },
      { path: 'inbound-routes', name: 'inbound-routes', component: () => import('../views/inbound/InboundRoutes.vue'), meta: { title: 'Inbound Routes' } },
      { path: 'messages', name: 'messages', component: () => import('../views/messages/Messages.vue'), meta: { title: 'Messages' } },
      { path: 'messages/:id', name: 'message-detail', component: () => import('../views/messages/MessageDetail.vue'), meta: { title: 'Message' } },
      { path: 'message-filters', name: 'message-filters', component: () => import('../views/messages/MessageFilters.vue'), meta: { title: 'Spam Filters' } },
      { path: 'forms', name: 'forms', component: () => import('../views/forms/Forms.vue'), meta: { title: 'Forms' } },
      { path: 'forms/:id', name: 'form-detail', component: () => import('../views/forms/FormDetail.vue'), meta: { title: 'Form' } },
      { path: 'templates', name: 'templates', component: () => import('../views/templates/Templates.vue'), meta: { title: 'Templates' } },
      { path: 'templates/preview', name: 'template-preview-general', component: () => import('../views/emails/EmailPreview.vue'), meta: { title: 'Template Preview' } },
      { path: 'templates/:id/preview', name: 'template-preview', component: () => import('../views/templates/TemplatePreview.vue'), meta: { title: 'Template Preview' } },
      { path: 'templates/:id/versions', name: 'template-detail', component: () => import('../views/templates/TemplateDetail.vue'), meta: { title: 'Template Versions' } },
      { path: 'templates/:id/versions/:versionId/localizations/:localizationId/edit', name: 'template-editor', component: () => import('../views/templates/TemplateEditor.vue'), meta: { title: 'Template Editor' } },
      { path: 'templates/:id/versions/:versionId/localizations/:localizationId/builder', name: 'template-builder', component: () => import('../views/templates/EmailBuilder.vue'), meta: { title: 'Email Builder' } },
      { path: 'languages', name: 'languages', component: () => import('../views/languages/Languages.vue'), meta: { title: 'Languages' } },
      { path: 'stylesheets', name: 'stylesheets', component: () => import('../views/stylesheets/Stylesheets.vue'), meta: { title: 'Stylesheets' } },
      { path: 'smtp-servers', name: 'smtp-servers', component: () => import('../views/smtp/SmtpServers.vue'), meta: { title: 'SMTP Servers' } },
      { path: 'smtp-servers/:id', name: 'smtp-server-detail', component: () => import('../views/smtp/SmtpServerDetail.vue'), meta: { title: 'SMTP Server' } },
      { path: 'domains', name: 'domains', component: () => import('../views/domains/Domains.vue'), meta: { title: 'Domains' } },
      { path: 'webhooks', name: 'webhooks', component: () => import('../views/webhooks/Webhooks.vue'), meta: { title: 'Webhooks' } },
      { path: 'webhook-deliveries', name: 'webhook-deliveries', component: () => import('../views/webhooks/WebhookDeliveries.vue'), meta: { title: 'Webhook Deliveries' } },
      { path: 'bounces', name: 'bounces', component: () => import('../views/bounces/Bounces.vue'), meta: { title: 'Bounces' } },
      { path: 'contacts', name: 'contacts', component: () => import('../views/contacts/Contacts.vue'), meta: { title: 'Contacts' } },
      { path: 'contacts/:id', name: 'contact-detail', component: () => import('../views/contacts/ContactDetail.vue'), meta: { title: 'Contact' } },
      { path: 'subscribers', name: 'subscribers', component: () => import('../views/subscribers/Subscribers.vue'), meta: { title: 'Subscribers' } },
      // RF-F076: tag management + the tag-filtered subscriber listing. Static
      // segment, so it ranks above subscribers/:id regardless of order.
      { path: 'subscribers/tags', name: 'subscriber-tags', component: () => import('../views/subscribers/SubscriberTags.vue'), meta: { title: 'Subscriber Tags' } },
      { path: 'subscribers/:id', name: 'subscriber-detail', component: () => import('../views/subscribers/SubscriberDetail.vue'), meta: { title: 'Subscriber' } },
      { path: 'subscriber-lists', name: 'subscriber-lists-page', component: () => import('../views/subscriber-lists/SubscriberLists.vue'), meta: { title: 'Subscriber Lists' } },
      { path: 'subscriber-lists/:id', name: 'subscriber-list-detail', component: () => import('../views/subscriber-lists/SubscriberListDetail.vue'), meta: { title: 'Subscriber List' } },
      { path: 'segments', name: 'segments', component: () => import('../views/segments/Segments.vue'), meta: { title: 'Segments' } },
      { path: 'automations', name: 'automations', component: () => import('../views/automations/AutomationsDashboard.vue'), meta: { title: 'Automations' } },
      { path: 'automations/new', name: 'automation-new', component: () => import('../views/automations/AutomationBuilder.vue'), meta: { title: 'New Automation' } },
      { path: 'automations/:id/edit', name: 'automation-edit', component: () => import('../views/automations/AutomationBuilder.vue'), meta: { title: 'Edit Automation' } },
      { path: 'automations/:id', name: 'automation-detail', component: () => import('../views/automations/AutomationDetail.vue'), meta: { title: 'Automation' } },
      { path: 'unsubscribe-lists', name: 'unsubscribe-lists-page', component: () => import('../views/unsubscribe-lists/UnsubscribeLists.vue'), meta: { title: 'Unsubscribe Lists' } },
      { path: 'unsubscribe-lists/:id', name: 'unsubscribe-list-detail', component: () => import('../views/unsubscribe-lists/UnsubscribeListDetail.vue'), meta: { title: 'Unsubscribe List' } },
      { path: 'campaigns', name: 'campaigns', component: () => import('../views/campaigns/Campaigns.vue'), meta: { title: 'Campaigns' } },
      { path: 'campaigns/:id', name: 'campaign-detail', component: () => import('../views/campaigns/CampaignDetail.vue'), meta: { title: 'Campaign' } },
      { path: 'analytics', name: 'analytics', component: () => import('../views/analytics/Analytics.vue'), meta: { title: 'Analytics' } },
      { path: 'audit-log', name: 'audit-log', component: () => import('../views/audit/AuditLog.vue'), meta: { title: 'Audit Log' } },
      { path: 'audit-log/:id', name: 'audit-log-detail', component: () => import('../views/audit/AuditLogDetail.vue'), meta: { title: 'Audit Event' } },
      { path: 'logs/messages', name: 'logs-messages', component: () => import('../views/logs/MessageHistory.vue'), meta: { auth: true, title: 'Logs · Message History' } },
      { path: 'logs/messages/:uuid', name: 'logs-message-detail', component: () => import('../views/logs/MessageDetail.vue'), meta: { auth: true, title: 'Logs · Message Detail' } },
      { path: 'logs/incoming', name: 'logs-incoming', component: () => import('../views/logs/IncomingWebhooks.vue'), meta: { auth: true, title: 'Logs · Incoming Webhooks' } },
      { path: 'logs/outgoing', name: 'logs-outgoing', component: () => import('../views/logs/OutgoingWebhooks.vue'), meta: { auth: true, title: 'Logs · Outgoing Webhooks' } },
      { path: 'logs/audit', name: 'logs-audit', component: () => import('../views/logs/AuditLogs.vue'), meta: { auth: true, title: 'Logs · Audit Log' } },
      { path: 'settings', name: 'settings', component: () => import('../views/settings/Settings.vue'), meta: { title: 'Settings' } },
      { path: 'workspaces', name: 'workspaces', component: () => import('../views/workspaces/Workspaces.vue'), meta: { title: 'Workspaces' } },
      { path: 'workspaces/:id', name: 'workspace-detail', component: () => import('../views/workspaces/WorkspaceSettings.vue'), meta: { title: 'Workspace Settings' } },
      { path: 'workspaces/:id/members', name: 'workspace-members', component: () => import('../views/workspaces/WorkspaceMembers.vue'), meta: { title: 'Workspace Members' } },
      { path: 'about', name: 'about', component: () => import('../views/about/About.vue'), meta: { title: 'About' } },
      { path: 'profile', name: 'profile', component: () => import('../views/auth/Profile.vue'), meta: { title: 'Profile' } },
      { path: 'change-password', redirect: '/profile' },
      // Admin
      { path: 'notifications', name: 'notifications', component: () => import('../views/Notifications.vue'), meta: { title: 'Notifications' } },
      { path: 'admin/users', name: 'admin-users', component: () => import('../views/admin/Users.vue'), meta: { admin: true, title: 'Admin · Users' } },
      { path: 'admin/users/:id', name: 'admin-user-detail', component: () => import('../views/admin/UserDetail.vue'), meta: { admin: true, title: 'Admin · User' } },
      { path: 'admin/mailboxes', name: 'admin-mailboxes', component: () => import('../views/admin/Mailboxes.vue'), meta: { admin: true, title: 'Admin · Mailboxes' } },
      { path: 'admin/dashboard', name: 'admin-dashboard', component: () => import('../views/admin/Dashboard.vue'), meta: { admin: true, title: 'Admin · Dashboard' } },
      // The page was called Metrics until it grew a health summary and quick
      // links; keep the old path working for bookmarks and muscle memory.
      { path: 'admin/metrics', redirect: '/admin/dashboard' },
      { path: 'admin/announcements', name: 'admin-announcements', component: () => import('../views/admin/Announcements.vue'), meta: { admin: true, title: 'Admin · Announcements' } },
      { path: 'admin/workspaces', name: 'admin-workspaces', component: () => import('../views/admin/Workspaces.vue'), meta: { admin: true, title: 'Admin · Workspaces' } },
      { path: 'admin/workspaces/:id', name: 'admin-workspace-detail', component: () => import('../views/admin/WorkspaceDetail.vue'), meta: { admin: true, title: 'Admin · Workspace' } },
      { path: 'admin/domains', name: 'admin-domains', component: () => import('../views/admin/Domains.vue'), meta: { admin: true, title: 'Admin · Domains' } },
      { path: 'admin/domains/:id', name: 'admin-domain-detail', component: () => import('../views/admin/DomainDetail.vue'), meta: { admin: true, title: 'Admin · Domain' } },
      { path: 'admin/events', name: 'admin-events', component: () => import('../views/admin/Events.vue'), meta: { admin: true, title: 'Admin · Events' } },
      { path: 'admin/events/:id', name: 'admin-event-detail', component: () => import('../views/admin/EventDetail.vue'), meta: { admin: true, title: 'Admin · Event' } },
      { path: 'admin/plans', name: 'admin-plans', component: () => import('../views/admin/Plans.vue'), meta: { admin: true, title: 'Admin · Plans' } },
      { path: 'admin/plans/:id', name: 'admin-plan-detail', component: () => import('../views/admin/PlanDetail.vue'), meta: { admin: true, title: 'Admin · Plan' } },
      { path: 'admin/servers', name: 'admin-servers', component: () => import('../views/admin/Servers.vue'), meta: { admin: true, title: 'Admin · Servers' } },
      { path: 'admin/servers/:id', name: 'admin-server-detail', component: () => import('../views/admin/ServerDetail.vue'), meta: { admin: true, title: 'Admin · Server' } },
      { path: 'admin/jobs', name: 'admin-jobs', component: () => import('../views/admin/Jobs.vue'), meta: { admin: true, title: 'Admin · Jobs' } },
      { path: 'admin/oauth', name: 'admin-oauth', component: () => import('../views/admin/OAuthProviders.vue'), meta: { admin: true, title: 'Admin · OAuth Providers' } },
      { path: 'admin/settings', name: 'admin-settings', component: () => import('../views/admin/Settings.vue'), meta: { admin: true, title: 'Admin · Settings' } },
      { path: 'admin/security', name: 'admin-security', component: () => import('../views/admin/security/SecurityOverview.vue'), meta: { admin: true, title: 'Admin · Security' } },
      { path: 'admin/security/blocked', name: 'admin-security-blocked', component: () => import('../views/admin/security/SecurityBlocked.vue'), meta: { admin: true, title: 'Admin · Blocked IPs' } },
      { path: 'admin/security/events', name: 'admin-security-events', component: () => import('../views/admin/security/SecurityEvents.vue'), meta: { admin: true, title: 'Admin · Detection Events' } },
      { path: 'admin/security/rules', name: 'admin-security-rules', component: () => import('../views/admin/security/SecurityRules.vue'), meta: { admin: true, title: 'Admin · Detection Rules' } },
      { path: 'admin/security/allowlist', name: 'admin-security-allowlist', component: () => import('../views/admin/security/SecurityAllowlist.vue'), meta: { admin: true, title: 'Admin · Allowlist' } },
    ],
  },
  {
    // Public marketing site. Shares the '/' base with the authed dashboard
    // parent above — vue-router resolves '/' to the dashboard (its only
    // empty-path child) while every marketing child owns a distinct path.
    // Anonymous visitors hitting '/' are redirected to the marketing home in
    // beforeEach instead of straight to login.
    path: '/',
    component: () => import('../layouts/MarketingLayout.vue'),
    children: [
      { path: 'home', name: 'marketing-home', component: () => import('../views/marketing/HomePage.vue'), meta: { title: 'Self-hosted email infrastructure' } },
      { path: 'features', name: 'marketing-features', component: () => import('../views/marketing/FeaturesPage.vue'), meta: { title: 'Features' } },
      { path: 'features/:slug', name: 'marketing-feature-detail', component: () => import('../views/marketing/FeatureDetailPage.vue'), meta: { title: 'Feature' } },
      { path: 'self-host', name: 'marketing-self-host', component: () => import('../views/marketing/SelfHostPage.vue'), meta: { title: 'Self-host' } },
      { path: 'developers', name: 'marketing-developers', component: () => import('../views/marketing/DevelopersPage.vue'), meta: { title: 'Developers' } },
      { path: 'pricing', name: 'marketing-pricing', component: () => import('../views/marketing/PricingPage.vue'), meta: { title: 'Pricing' } },
      { path: 'open-source', name: 'marketing-open-source', component: () => import('../views/marketing/OpenSourcePage.vue'), meta: { title: 'Why open source' } },
      { path: 'use-cases', name: 'marketing-use-cases', component: () => import('../views/marketing/UseCasesPage.vue'), meta: { title: 'Use cases' } },
      { path: 'about', name: 'marketing-about', component: () => import('../views/marketing/AboutPage.vue'), meta: { title: 'About' } },
      { path: 'contact', name: 'marketing-contact', component: () => import('../views/marketing/ContactPage.vue'), meta: { title: 'Contact' } },
      { path: 'blog', name: 'marketing-blog', component: () => import('../views/marketing/BlogPage.vue'), meta: { title: 'Blog' } },
      { path: 'changelog', name: 'marketing-changelog', component: () => import('../views/marketing/ChangelogPage.vue'), meta: { title: 'Changelog' } },
      { path: 'privacy', name: 'marketing-privacy', component: () => import('../views/marketing/LegalPage.vue'), meta: { title: 'Privacy policy' } },
      { path: 'terms', name: 'marketing-terms', component: () => import('../views/marketing/LegalPage.vue'), meta: { title: 'Terms of service' } },
      { path: 'security', name: 'marketing-security', component: () => import('../views/marketing/LegalPage.vue'), meta: { title: 'Security' } },
    ],
  },
  {
    path: '/:pathMatch(.*)*',
    name: 'not-found',
    component: () => import('../views/NotFound.vue'),
    meta: { title: 'Page not found' },
  },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()

  if (to.meta.auth && !auth.isAuthenticated) {
    // The app root doubles as the signed-out landing: show the marketing home
    // instead of forcing a login screen for the bare URL. Every other authed
    // path still bounces to login.
    if (!to.name || to.name === 'dashboard') {
      return { name: 'marketing-home' }
    }
    return { name: 'login' }
  }
  if (to.meta.guest && auth.isAuthenticated) {
    return { name: 'dashboard' }
  }
  if (to.meta.admin && !auth.isAdmin) {
    return { name: 'dashboard' }
  }

  // Resolve the active workspace before any authenticated view mounts, so the
  // X-Posta-Workspace-Id header is set on its first scoped request. Without
  // this, on a fresh login the dashboard's stats/emails calls race the
  // (unawaited) fetchWorkspaces() and go out header-less. Runs once — later
  // navigations reuse the already-loaded store.
  if (to.meta.auth && auth.isAuthenticated) {
    const ws = useWorkspaceStore()
    if (ws.workspaces.length === 0) {
      await ws.fetchWorkspaces()
    }
  }
})

router.afterEach((to) => {
  const pageTitle = to.meta.title as string | undefined
  document.title = pageTitle ? `${pageTitle} · ${APP_NAME}` : DEFAULT_TITLE
})

export default router
