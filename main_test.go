package main

import (
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
)

func point(ts string, usd float64) types.Datapoint {
	t, _ := time.Parse(time.RFC3339, ts)
	return types.Datapoint{Timestamp: aws.Time(t), Maximum: aws.Float64(usd)}
}

func TestMonthlyBills(t *testing.T) {
	points := []types.Datapoint{
		point("2026-10-30T00:00:00Z", 0.70),
		point("2026-10-31T00:00:00Z", 0.72),
		// The estimate resets when a new month starts.
		point("2026-11-01T00:00:00Z", 0.02),
		point("2026-11-29T00:00:00Z", 1.59),
		point("2026-11-15T00:00:00Z", 0.90),
		{Timestamp: nil, Maximum: aws.Float64(99)},
	}

	got := monthlyBills(points)

	want := map[string]float64{"2026-10": 0.72, "2026-11": 1.59}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for month, usd := range want {
		if got[month] != usd {
			t.Errorf("%s: got %v, want %v", month, got[month], usd)
		}
	}
}

type fakeCostExplorer struct {
	pages []*costexplorer.GetCostAndUsageOutput
	calls []costexplorer.GetCostAndUsageInput
}

func (f *fakeCostExplorer) GetCostAndUsage(_ context.Context, in *costexplorer.GetCostAndUsageInput, _ ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error) {
	f.calls = append(f.calls, *in)
	return f.pages[len(f.calls)-1], nil
}

func group(tag, service, usd string) cetypes.Group {
	return cetypes.Group{
		Keys:    []string{tag, service},
		Metrics: map[string]cetypes.MetricValue{"UnblendedCost": {Amount: aws.String(usd)}},
	}
}

func TestWorkloadBills(t *testing.T) {
	ce := &fakeCostExplorer{pages: []*costexplorer.GetCostAndUsageOutput{
		{
			NextPageToken: aws.String("page-2"),
			ResultsByTime: []cetypes.ResultByTime{
				{Groups: []cetypes.Group{group("Namespace$foo", "Amazon DynamoDB", "0.25")}},
				{Groups: []cetypes.Group{group("Namespace$foo", "Amazon DynamoDB", "0.5")}},
			},
		},
		{
			ResultsByTime: []cetypes.ResultByTime{
				{Groups: []cetypes.Group{group("Namespace$", "Tax", "0.125")}},
			},
		},
	}}

	got, err := workloadBills(context.Background(), ce, time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	want := map[workloadService]float64{
		{"foo", "Amazon DynamoDB"}: 0.75,
		{"untagged", "Tax"}:        0.125,
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, usd := range want {
		if got[k] != usd {
			t.Errorf("%v: got %v, want %v", k, got[k], usd)
		}
	}
	if start, end := *ce.calls[0].TimePeriod.Start, *ce.calls[0].TimePeriod.End; start != "2026-11-24" || end != "2026-12-24" {
		t.Errorf("window: got %s to %s", start, end)
	}
	if token := aws.ToString(ce.calls[1].NextPageToken); token != "page-2" {
		t.Errorf("second call: got page token %q", token)
	}
}
