# Project agent instructions

- Keep changes small and boring; reuse existing components/utilities before adding new ones.
- Run `bun run check` before handing off changes that touch app code.
- There are no releases: every push to `main` builds and publishes the `latest` and `sha-<commit>` images.
- Write commits in Conventional Commits format:
  - `feat(scope): add new capability`
  - `fix(scope): correct broken behavior`
  - `perf(scope): improve performance`
  - `docs(scope): update documentation`
  - `refactor(scope): simplify without behavior change`
  - `chore(scope): maintenance`
- Other valid types: `revert`, `test`, `build`, `ci`, `deps`.
- Mark breaking changes with `!` after the type/scope, and include a `BREAKING CHANGE:` footer.
