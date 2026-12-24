package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// AWS publishes billing metrics in us-east-1 only.
// CloudWatch keeps daily data for 455 days, about 15 months.
const (
	region   = "us-east-1"
	lookback = 455 * 24 * time.Hour
	interval = time.Hour
)

// Every Cost Explorer request costs $0.01, so workload bills refresh once a day.
// AWS itself only updates this data up to three times a day.
const (
	workloadInterval = 24 * time.Hour
	workloadDays     = 30
	workloadTag      = "Namespace"
)

// The platform mounts the aws-cost-exporter-credentials ManagedSecret here.
// Without it, as on a laptop, the SDK uses the usual AWS credential chain.
const credentialsFile = "/secrets/aws-cost-exporter-credentials/credentials"

var (
	billGauge = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "aws_bill_usd",
			Help: "AWS estimated bill for one calendar month (UTC), in US dollars",
		},
		[]string{"month"},
	)

	monthToDateGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "aws_bill_month_to_date_usd",
		Help: "AWS estimated bill so far this calendar month (UTC), in US dollars",
	})

	workloadGauge = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "aws_workload_bill_30d_usd",
			Help: "AWS bill over the last 30 full days (UTC) for one workload namespace and AWS service, in US dollars",
		},
		[]string{"workload", "service"},
	)

	lastSuccessGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "aws_bill_last_success_timestamp_seconds",
		Help: "Unix time of the last successful read from CloudWatch",
	})
)

// monthlyBills returns the highest daily value per UTC month.
// The estimate only grows within a month, so the highest value is that month's bill.
func monthlyBills(points []types.Datapoint) map[string]float64 {
	bills := map[string]float64{}
	for _, p := range points {
		if p.Timestamp == nil || p.Maximum == nil {
			continue
		}
		month := p.Timestamp.UTC().Format("2006-01")
		if *p.Maximum > bills[month] {
			bills[month] = *p.Maximum
		}
	}
	return bills
}

func fetch(ctx context.Context, client *cloudwatch.Client, now time.Time) ([]types.Datapoint, error) {
	// Midnight UTC aligns each daily bucket to one UTC day, so no bucket spans two months.
	end := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	out, err := client.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace:  aws.String("AWS/Billing"),
		MetricName: aws.String("EstimatedCharges"),
		Dimensions: []types.Dimension{{Name: aws.String("Currency"), Value: aws.String("USD")}},
		StartTime:  aws.Time(end.Add(-lookback)),
		EndTime:    aws.Time(end),
		Period:     aws.Int32(86400),
		Statistics: []types.Statistic{types.StatisticMaximum},
	})
	if err != nil {
		return nil, err
	}
	return out.Datapoints, nil
}

func update(ctx context.Context, client *cloudwatch.Client) {
	now := time.Now()
	points, err := fetch(ctx, client, now)
	if err != nil {
		slog.Error("read CloudWatch", "err", err)
		return
	}

	bills := monthlyBills(points)
	for month, usd := range bills {
		billGauge.WithLabelValues(month).Set(usd)
	}
	monthToDateGauge.Set(bills[now.UTC().Format("2006-01")])
	lastSuccessGauge.SetToCurrentTime()
	slog.Info("bill updated", "months", len(bills))
}

type costExplorer interface {
	GetCostAndUsage(context.Context, *costexplorer.GetCostAndUsageInput, ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error)
}

type workloadService struct{ workload, service string }

// workloadBills returns what AWS billed each workload over the last 30 full days, by service.
// The platform tags every AWS resource it makes with the workload's namespace.
func workloadBills(ctx context.Context, client costExplorer, now time.Time) (map[workloadService]float64, error) {
	end := now.UTC().Truncate(24 * time.Hour)
	in := &costexplorer.GetCostAndUsageInput{
		TimePeriod: &cetypes.DateInterval{
			Start: aws.String(end.AddDate(0, 0, -workloadDays).Format(time.DateOnly)),
			End:   aws.String(end.Format(time.DateOnly)),
		},
		// The window can cross months, which gives one result per month to add up.
		Granularity: cetypes.GranularityMonthly,
		Metrics:     []string{"UnblendedCost"},
		GroupBy: []cetypes.GroupDefinition{
			{Type: cetypes.GroupDefinitionTypeTag, Key: aws.String(workloadTag)},
			{Type: cetypes.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")},
		},
	}

	bills := map[workloadService]float64{}
	for {
		out, err := client.GetCostAndUsage(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, month := range out.ResultsByTime {
			for _, g := range month.Groups {
				if len(g.Keys) != 2 {
					continue
				}
				// Tag keys arrive as "Namespace$my-app". Untagged spend has nothing after the $.
				workload := strings.TrimPrefix(g.Keys[0], workloadTag+"$")
				if workload == "" {
					workload = "untagged"
				}
				usd, err := strconv.ParseFloat(aws.ToString(g.Metrics["UnblendedCost"].Amount), 64)
				if err != nil {
					return nil, err
				}
				bills[workloadService{workload, g.Keys[1]}] += usd
			}
		}
		if out.NextPageToken == nil {
			return bills, nil
		}
		in.NextPageToken = out.NextPageToken
	}
}

func updateWorkloads(ctx context.Context, client costExplorer) error {
	bills, err := workloadBills(ctx, client, time.Now())
	if err != nil {
		return err
	}
	workloadGauge.Reset()
	for k, usd := range bills {
		workloadGauge.WithLabelValues(k.workload, k.service).Set(usd)
	}
	slog.Info("workload bills updated", "series", len(bills))
	return nil
}

func run(ctx context.Context, cw *cloudwatch.Client, ce costExplorer) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var workloadsRead time.Time
	for {
		update(ctx, cw)
		// A failed read tries again on the next hourly tick.
		if time.Since(workloadsRead) >= workloadInterval {
			if err := updateWorkloads(ctx, ce); err != nil {
				slog.Error("read Cost Explorer", "err", err)
			} else {
				workloadsRead = time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	opts := []func(*config.LoadOptions) error{config.WithRegion(region)}
	if _, err := os.Stat(credentialsFile); err == nil {
		opts = append(opts, config.WithSharedCredentialsFiles([]string{credentialsFile}))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		slog.Error("load AWS config", "err", err)
		os.Exit(1)
	}

	prometheus.MustRegister(billGauge, monthToDateGauge, workloadGauge, lastSuccessGauge)
	go run(ctx, cloudwatch.NewFromConfig(cfg), costexplorer.NewFromConfig(cfg))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	go func() {
		slog.Info("starting aws-cost-exporter", "port", port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")
	// Kubernetes sends SIGKILL after 30s, so finish draining well before that.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown", "err", err)
	}
}
