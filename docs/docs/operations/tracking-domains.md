---
sidebar_position: 3
title: Custom Tracking Domains
description: Per-workspace branded tracking hostnames — DNS records (TXT verification, CNAME), reverse-proxy host routing, and rollout notes (RF-F029)
---

# Custom Tracking Domains

A workspace can brand every tracking URL it generates — click redirects, the
open-tracking pixel, unsubscribe links, double-opt-in confirmations and the
hosted "view in browser" page — with its own hostname instead of the instance
domain. A workspace admin configures the hostname under
**Workspace → Settings → Custom Tracking Domain**; once the hostname is
ownership-verified, every `/t/*` URL generated for that workspace's emails
(campaign and transactional alike) uses it as the base URL.

This page is the operator's side of the feature (RF-F029): what DNS to publish
and what the reverse proxy must do.

## How it works

- The hostname and its verification state live on the workspace's settings row
  (`workspace_settings.tracking_domain` / `tracking_domain_token` /
  `tracking_domain_verified`).
- Ownership is proven with a **TXT record** carrying a per-workspace token — the
  same mechanism sender-domain verification uses, with a `posta-tracking=`
  prefix so the two record purposes stay distinguishable.
- Until verification succeeds the hostname is stored but **never used**: URL
  generation only reads rows where `tracking_domain_verified` is true, so an
  unverified or pending hostname can never appear in a recipient-facing link.
- After verification, links, pixels, web-view and DOI-confirm URLs for that
  workspace are built on `https://<hostname>` instead of the instance domain.
  **The signed tokens do not change**: the per-message HMAC signatures cover
  only the message/list identifiers, never the base URL, so a link minted
  before the switch and one minted after differ only in the host they point
  at. This is pinned by regression tests
  (`internal/services/tracking/tracking_domain_test.go`).

## DNS records

For a tracking hostname `track.brand.example` and this deployment's app host
`app.instance.example`, publish:

| Type  | Host                   | Value                          | Purpose |
|-------|------------------------|--------------------------------|---------|
| CNAME | `track.brand.example`  | `app.instance.example.`        | Routes tracking traffic to this deployment |
| TXT   | `track.brand.example`  | `posta-tracking=<token>`       | Proves control of the hostname; the token is shown in the workspace settings UI |

The TXT record is an additional record on the same name — a name can carry a
CNAME plus TXT records (the CNAME restriction only forbids other *address*
records coexisting with it). The token changes whenever the hostname is
changed, and verification resets at that point.

Verification is a live DNS lookup performed when the workspace admin presses
**Verify** in the settings UI (`POSTA_DNS_*` provider automation is not
involved). TXT propagation can lag; the check simply fails safely and can be
retried at any time.

## Reverse-proxy host routing

The application itself is host-agnostic: the `/t/*` endpoints are registered as
plain paths (`internal/routes/tracking_routes.go`) and the handlers authenticate
requests purely by the HMAC signature/token in the URL — the `Host` header is
never inspected. That means **the app needs no configuration per tracking
domain; the reverse proxy does**:

1. **Route by `Host`.** The proxy must forward requests whose `Host` (or SNI
   name) is any configured tracking hostname to the same upstream as the
   instance's app host. With nginx, add the tracking hostnames to the
   `server_name` list of the existing app `server` block (or generate a
   `server` block per hostname) so they hit the same `proxy_pass` upstream.
   With Traefik/Caddy, point a router/host rule for the tracking hostname at
   the same service. A default catch-all vhost that forwards everything to the
   app also works.
2. **No path rewriting.** Forward `/t/*` (and everything else) verbatim — the
   signed URLs are path-sensitive.
3. **TLS per hostname.** Each tracking hostname needs a certificate the
   recipients' browsers/mail clients will trust: either a per-hostname ACME
   certificate (Let's Encrypt HTTP-01 through the proxy) or a wildcard
   certificate if the tracking hostnames are subdomains of a zone the operator
   controls. The app always generates `https://` URLs for verified tracking
   domains; a hostname without working TLS will produce links that fail to
   load.
4. **Do not block or cache.** The pixel (`/t/o/…gif`) must return the GIF with
   no caching (the app sends `Cache-Control: no-cache`), and the click
   redirect must not be pre-fetched or followed by the proxy.

Because the proxy decides by hostname, an operator can serve many workspaces'
tracking domains from one deployment — each hostname simply joins the routing
rule.

## Propagation and caching

The tracking service caches the workspace → base-URL resolution for two
minutes (`baseURLCacheTTL` in `internal/services/tracking/tracking.go`). A
freshly verified domain therefore starts appearing in newly generated URLs
within that window, and an un-verification (hostname changed) keeps old URLs
being generated for at most the same window. Links already embedded in sent
email are unaffected either way — they keep working, because the tokens are
host-independent.

## Limits and notes

- One tracking hostname per workspace; it must be a valid hostname with at
  least one dot (no ports, no paths) — it has to be CNAME-able and needs a
  publicly trusted certificate.
- Only `https://` base URLs are generated for custom domains.
- Unsubscribes, DOI confirmations and the web view served under the custom
  domain are the same public endpoints as on the instance domain — the same
  bot filtering, rate limiting and audit trail apply.
- Removing the hostname (or failing its re-verification after a change) falls
  back to the instance domain for newly generated URLs; previously sent links
  continue to work because the proxy still routes the instance host.
