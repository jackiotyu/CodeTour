# CodeTour

Turn Git diffs into an offline, single-file interactive code review report (`report.html`).

## Quick Start

```bash
make build
codetour prepare --scope worktree
codetour validate --manifest .codetour/current/manifest.json --tour .codetour/current/tour.json --snapshot .codetour/current/snapshot.json
codetour render --input .codetour/current --open
```

Optional skill: copy or symlink `skills/review-tour` into your agent's skills directory and invoke `/review-tour`.

Use `codetour schema --list` to inspect the JSON Schema contracts (`manifest`, `llm-input`, `llm-batch`, `batch-summary`, `tour`).

## License

MIT
