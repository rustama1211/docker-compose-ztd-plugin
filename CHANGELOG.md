# Changelog

## 0.6.0

Fork release (rustama1211) based on upstream 0.5.1.

- Expanded Traefik label support: HTTP router `entrypoints`, `middlewares`, `service`, `priority`, `ruleSyntax` and TLS (`certresolver`, `options`, `domains`); HTTP service `scheme`, `weight`, `strategy`, `serversTransport`, `passHostHeader`, `responseForwarding.flushInterval`; sticky cookie sessions; generic HTTP middlewares (all types); TCP router `middlewares` and TLS (`passthrough`, `certresolver`, `options`); TCP service `terminationDelay` and `proxyProtocol.version`; UDP routers and services.
- Label keys are matched case-insensitively, and HTTP routers can use any name independent of the compose service name.
- Blue-green and canary keep full TCP TLS options and middlewares, and preserve existing middlewares and UDP sections in the dynamic config.
- A bare `tls=false` on a TCP router now disables TLS.
- Fixed null config output in the bash implementation when a service has no healthcheck or sticky labels.
- Install scripts now point to the rustama1211 fork.

## 0.5.1

- Added blue-green and canary deployment strategies, including safer rollout flags and deployment guards.
- Added runtime metrics and canary lifetime statistics to improve visibility during deploys.
- Added support for TCP and TLS configuration blocks for broader routing scenarios.
- Improved operational reliability with automatic cleanup, better unhealthy-container logging, and shared failure logs across strategies.
- Improved deployment setup by creating required Traefik config directories and cleaning stale state files on startup.
- Updated docs with clearer descriptions, refreshed README content, and a new systemd usage example.
