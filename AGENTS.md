# aws-cost-exporter

Go Prometheus exporter for the AWS bill. Single `main.go`, no frameworks. [README](./README.md) lists the metrics.

## Rules

- **Never run `git add`, `git commit`, `git push`, or any git command that writes to history or remotes.** Output the commands for the user to run.
- **Never add a `Co-Authored-By` trailer or a "Generated with Claude Code" line** to commit messages or PR descriptions.
- **Always give a suggested commit message** when a task needs a commit.

### Pre-commit safety check

Before telling the user to commit, run `/security-review`. Once it says the changes are safe, offer a suggested commit message.

## Philosophy: Grug-Brained Development

> "Complexity very, very bad." ([grugbrain.dev](https://grugbrain.dev/))

- **Say no.** Add no feature or abstraction until it earns its place.
- **Scrutinize every new piece of complexity.** Each new dependency, file, setting, hook or abstraction has to earn its place. Before adding one, ask whether you can skip it or reuse what's already here. If something feels too complex, say so.
- **Boring, obvious code wins.**
- **Comments say why, in two or three lines.**

## How it works

- Reads `AWS/Billing EstimatedCharges` in us-east-1 once an hour with `GetMetricStatistics`, which is free-tier.
- Takes the highest daily value per UTC month. The estimate only grows within a month, so that is the month's bill.
- Reads each workload's last 30 days from Cost Explorer once a day, grouped by the `Namespace` tag. Each request costs $0.01, so never move it to the hourly read.
- Credentials come from `/secrets/aws-cost-exporter-credentials/credentials`, the file the ManagedSecret mounts. Without it, the SDK uses the usual credential chain.

## Commands

| Command | What it does |
|---|---|
| `just ci` | Lint, test and build. Run before pushing |
| `just run` | Start locally with your AWS credentials |
| `just test` | Tests with the race detector |

## CI

`.github/workflows/ci.yml` runs `test`, then `build-and-push` (ARM64, to `ghcr.io/cujarrett/aws-cost-exporter`), then `deploy`. `deploy` writes the new tag into `aws-cost-exporter/aws-cost-exporter.yaml` in homelab-workspaces. It needs the `HOMELAB_WORKSPACES_APP_KEY` Actions secret.
