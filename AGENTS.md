# Repository Guidelines

## Project Structure & Module Organization

- `apps/desktop/` contains Electron main/preload code in `src/main/`, React UI code in `src/renderer/`, and Vitest suites in `tests/` or beside source files.
- `services/agent/` contains the Go agent, with its entry point in `cmd/agent/` and packages under `internal/`.
- `scripts/` holds cross-platform build, test, packaging, and public-tree checks.
- `tests/ipp/` contains protocol fixtures. `docs/` contains architecture, security, logging, platform, and queue documentation.
- Desktop icons, installer scripts, and packaging resources are under `apps/desktop/build/`. Generated `dist/`, `release/`, `output/`, `.cache/`, and `resources/bin/` content must not be committed.

## Build, Test, and Development Commands

- `npm ci` installs the exact JavaScript dependency set. Use Node.js 22.12+ and Go 1.25+.
- `npm run dev` builds the Go agent and starts Vite, TypeScript watch mode, and Electron.
- `npm run dev:web` starts only the renderer for visual development.
- `npm run typecheck` validates all TypeScript surfaces.
- `npm test` runs all Go and Vitest suites.
- `npm run build` builds the host agent and production Electron bundles.
- `npm run verify` runs public-tree checks, type checking, tests, and the complete build. Run it before every pull request.

## Coding Style & Naming Conventions

Follow `.editorconfig`: UTF-8, LF endings, two-space indentation, and tabs for Go. Run `gofmt` on Go changes. Use English throughout. Use `PascalCase` for React components, `camelCase` for TypeScript identifiers, and idiomatic Go package names. Keep platform behavior in files such as `platform_windows.go`.

## Testing Guidelines

Use Vitest for desktop behavior and Go's `testing` package for the agent. Name tests `*.test.ts` or `*_test.go`. Every behavior fix needs a regression test. Network or printer changes also require a host/client validation table; distinguish physical testing from compile-only checks.

## Commit & Pull Request Guidelines

This source tree has no Git history yet. Use short, imperative commit subjects with an optional scope, for example `fix(discovery): refresh shared printers`. Keep pull requests focused, link relevant issues, explain user-visible behavior and remaining limitations, and include screenshots for UI changes. Confirm `npm run verify` passes and never attach unsanitized logs.

## Security & Configuration Tips

Development builds use `RelayPrint Development` data by default; use `RELAYPRINT_USER_DATA_DIR` for additional isolated instances. Never commit tokens, pairing codes, databases, logs, spool files, signing keys, or installers. Follow `SECURITY.md` for private vulnerability reporting, and treat the current unencrypted LAN transport as trusted-network-only.
