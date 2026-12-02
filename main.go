package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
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

func run(ctx context.Context, client *cloudwatch.Client) {
	update(ctx, client)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			update(ctx, client)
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

	prometheus.MustRegister(billGauge, monthToDateGauge, lastSuccessGauge)
	go run(ctx, cloudwatch.NewFromConfig(cfg))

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
