package service

import (
	"context"
	"errors"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/kurwall/kurwall/gen/kurwall/v1"
	"github.com/kurwall/kurwall/internal/coordinator/domain"
	"github.com/kurwall/kurwall/internal/coordinator/metrics"
)

// claimRepo overrides ClaimBatch and leaves the rest of the repository unused.
type claimRepo struct {
	domain.Repository
	claim domain.Claim
	err   error
}

func (r *claimRepo) ClaimBatch(context.Context, string, string, time.Time, time.Duration) (domain.Claim, error) {
	return r.claim, r.err
}

func (r *claimRepo) CommitBatch(context.Context, string, string, time.Time) error { return nil }

func (r *claimRepo) ReleaseBatch(context.Context, string, string) error { return nil }

func (r *claimRepo) LookupASNForIPs(context.Context, []string) (map[string]domain.ASNInfo, error) {
	return nil, errors.New("no ASN data in ingest metrics test")
}

func TestIngestRecordsMetrics(t *testing.T) {
	now := time.Now().UnixNano()
	event := &kurwallv1.NetworkEvent{
		EventId: "evt-metrics",
		Event: &kurwallv1.NetworkEvent_Flow{Flow: &kurwallv1.FlowEvent{
			SrcIp: "10.0.0.1", DstIp: "203.0.113.10",
			StartedAtUnixNano: now, EndedAtUnixNano: now,
		}},
	}

	t.Run("accepted", func(t *testing.T) {
		metric := metrics.New("test")
		repo := &claimRepo{claim: domain.Claim{Claimed: true}}
		svc := NewEvents(repo, &stubWriter{}, nil, &stubPublisher{}, 10, time.Minute, metric)

		duplicate, err := svc.Ingest(context.Background(), "node-1", "batch-1", []*kurwallv1.NetworkEvent{event})
		if err != nil || duplicate {
			t.Fatalf("Ingest = (%v, %v), want (false, nil)", duplicate, err)
		}
		if got := metricValue(t, metric.IngestBatches.WithLabelValues("accepted")); got != 1 {
			t.Fatalf("accepted batches = %v, want 1", got)
		}
		if got := metricValue(t, metric.IngestEvents.WithLabelValues("flow")); got != 1 {
			t.Fatalf("flow events = %v, want 1", got)
		}
	})

	t.Run("duplicate", func(t *testing.T) {
		metric := metrics.New("test")
		repo := &claimRepo{claim: domain.Claim{Duplicate: true}}
		svc := NewEvents(repo, &stubWriter{}, nil, &stubPublisher{}, 10, time.Minute, metric)

		duplicate, err := svc.Ingest(context.Background(), "node-1", "batch-1", []*kurwallv1.NetworkEvent{event})
		if err != nil || !duplicate {
			t.Fatalf("Ingest = (%v, %v), want (true, nil)", duplicate, err)
		}
		if got := metricValue(t, metric.IngestBatches.WithLabelValues("duplicate")); got != 1 {
			t.Fatalf("duplicate batches = %v, want 1", got)
		}
		if got := metricValue(t, metric.IngestEvents.WithLabelValues("flow")); got != 0 {
			t.Fatalf("flow events = %v, want 0", got)
		}
	})

	t.Run("validation failure", func(t *testing.T) {
		metric := metrics.New("test")
		repo := &claimRepo{claim: domain.Claim{Claimed: true}}
		svc := NewEvents(repo, &stubWriter{}, nil, &stubPublisher{}, 10, time.Minute, metric)

		if _, err := svc.Ingest(context.Background(), "node-1", "", []*kurwallv1.NetworkEvent{event}); err == nil {
			t.Fatal("Ingest error = nil, want validation failure")
		}
		if got := metricValue(t, metric.IngestErrors.WithLabelValues("validation")); got != 1 {
			t.Fatalf("validation errors = %v, want 1", got)
		}
		if got := metricValue(t, metric.IngestBatches.WithLabelValues("rejected")); got != 1 {
			t.Fatalf("rejected batches = %v, want 1", got)
		}
	})

	t.Run("in flight", func(t *testing.T) {
		metric := metrics.New("test")
		repo := &claimRepo{claim: domain.Claim{}}
		svc := NewEvents(repo, &stubWriter{}, nil, &stubPublisher{}, 10, time.Minute, metric)

		if _, err := svc.Ingest(context.Background(), "node-1", "batch-1", []*kurwallv1.NetworkEvent{event}); err == nil {
			t.Fatal("Ingest error = nil, want in-flight failure")
		}
		if got := metricValue(t, metric.IngestBatches.WithLabelValues("in_flight")); got != 1 {
			t.Fatalf("in-flight batches = %v, want 1", got)
		}
	})

	t.Run("storage failure", func(t *testing.T) {
		metric := metrics.New("test")
		repo := &claimRepo{claim: domain.Claim{Claimed: true}}
		svc := NewEvents(repo, failingWriter{}, nil, &stubPublisher{}, 10, time.Minute, metric)

		if _, err := svc.Ingest(context.Background(), "node-1", "batch-1", []*kurwallv1.NetworkEvent{event}); err == nil {
			t.Fatal("Ingest error = nil, want storage failure")
		}
		if got := metricValue(t, metric.IngestErrors.WithLabelValues("event_store")); got != 1 {
			t.Fatalf("event_store errors = %v, want 1", got)
		}
		if got := metricValue(t, metric.IngestBatches.WithLabelValues("rejected")); got != 1 {
			t.Fatalf("rejected batches = %v, want 1", got)
		}
	})
}

type failingWriter struct{}

func (failingWriter) InsertBatch(context.Context, string, []domain.Event) error {
	return errors.New("clickhouse down")
}

func (failingWriter) Health(context.Context) error { return nil }

func metricValue(t *testing.T, m interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var metric dto.Metric
	if err := m.Write(&metric); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	if metric.GetCounter() != nil {
		return metric.GetCounter().GetValue()
	}
	if metric.GetGauge() != nil {
		return metric.GetGauge().GetValue()
	}
	t.Fatalf("metric is not a counter or gauge")
	return 0
}
