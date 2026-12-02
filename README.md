# aws-cost-exporter

Publishes the AWS bill as Prometheus metrics. It reads AWS's own bill estimate from CloudWatch once an hour.

## Metrics

| Metric | What it holds |
|---|---|
| `aws_bill_usd{month="2026-11"}` | The bill for one calendar month (UTC), for every month CloudWatch still keeps, about 15 |
| `aws_bill_month_to_date_usd` | The bill so far this month |
| `aws_bill_last_success_timestamp_seconds` | When the last CloudWatch read worked |

Every run rereads all 15 months. A fresh deploy has the full history on its first scrape, and an outage fills itself in on the next run.

## Configuration

The AWS key comes from `/secrets/aws-cost-exporter-credentials/credentials`, an AWS credentials file. The key needs `cloudwatch:GetMetricStatistics` only. Without that file, it uses your usual AWS credentials.

| Variable | Default | What it does |
|---|---|---|
| `PORT` | `8080` | Port for `/metrics` and `/healthz` |

## Cost

`GetMetricStatistics` falls in CloudWatch's free tier of 1 million requests a month. One read an hour is about 720.

## Run

```bash
just ci    # lint, test, build
just run   # uses your local AWS credentials
```

## Deployment

It runs as an `Api` on the homelab platform. The files live in `aws-cost-exporter/` in [homelab-workspaces](https://github.com/cujarrett/homelab-workspaces). CI writes the new image tag there on every push to `main`.

The key file comes from the `aws-cost-exporter-credentials` ManagedSecret. The exporter reads it once at startup, so a new key needs a pod restart.
