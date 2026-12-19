## Rules

- This repo is **public**. Never commit a real strategy file, a fixture generated from one, model weights, market data, `.env` or any credential. Examples, fixtures and tests use dummy numbers only. See `docs/adr/0001-strategy-as-runtime-secret.md`.
- Stage files by name; never `git add .` or `git add -A`. Run `pre-commit run --all-files` before pushing.
- Every change goes through a branch and a pull request. Never commit to `main`.
- Loop per PR: build it, review it, fix every finding, then merge it yourself (`gh pr merge --merge --delete-branch`, never `--admin`) once CI is green and the review is clean. Then start the next PR in the plan. Ask the user before a PR that touches real data from the private repo, and leave changes to these rules for the user to merge.
- Never edit `CONTRACT.md` here. It is changed in the private exporter first, then copied byte-identical.
- Current work plan: `docs/plans/phase-3.md` (Phases 1 and 2, `docs/plans/phase-1.md` and `docs/plans/phase-2.md`, are done). Roadmap: `docs/roadmap.md`.

## Agent skills

### Issue tracker

Issues are tracked in GitHub Issues via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

Default canonical labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.
