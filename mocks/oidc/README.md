# oidc-mock

A mock of an OpenID Connect and OAuth 2.0 provider for `mocks.adapter/v1`: authorization code with PKCE, client credentials, refresh, discovery, JWKS and userinfo, with signed tokens. TypeScript on Node 22.12 or newer; no runtime dependencies.

    cd mocks/oidc   # from the repository root
    npm ci && npm run build
    node dist/src/main.js serve --control 127.0.0.1:19100

- Test: `npm --prefix mocks/oidc test` (from the repository root, after `npm --prefix mocks/oidc ci`).
- Judge: `go -C conformance run ./cmd/mocks-conformance --manifest ../mocks/oidc/mocks.manifest.json` (from the repository root, with the mock running).
- An agent reads `SKILL.md`; the contract is `spec/MOCK_ADAPTER_V1.md`. Need only client credentials and a key set? Take `mocks/oauth2`; take this one when a person signs in.
- The signing key is made in memory at start and never written down; client secrets are made per run and shown only by the control surface.
- Loopback only. No login page, consent, registration or logout; no secret in an event or a log line.
