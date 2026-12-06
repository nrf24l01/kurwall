package live

import (
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/rs/zerolog"

	"github.com/kurwall/kurwall/internal/coordinator/metrics"
)

func TestLiveClientGaugeTracksRegistrations(t *testing.T) {
	metric := metrics.New("test")
	hub := New(zerolog.Nop(), metric)

	first := &client{}
	second := &client{}
	hub.register(first)
	if got := metricValue(t, metric.LiveClients.WithLabelValues(streamKindLegacy)); got != 1 {
		t.Fatalf("clients after one registration = %v, want 1", got)
	}

	hub.register(second)
	if got := metricValue(t, metric.LiveClients.WithLabelValues(streamKindLegacy)); got != 2 {
		t.Fatalf("clients after two registrations = %v, want 2", got)
	}

	hub.unregister(first)
	if got := metricValue(t, metric.LiveClients.WithLabelValues(streamKindLegacy)); got != 1 {
		t.Fatalf("clients after unregister = %v, want 1", got)
	}

	hub.unregister(second)
	if got := metricValue(t, metric.LiveClients.WithLabelValues(streamKindLegacy)); got != 0 {
		t.Fatalf("clients after all unregistered = %v, want 0", got)
	}
}

func TestIssueTicketCounts(t *testing.T) {
	metric := metrics.New("test")
	hub := New(zerolog.Nop(), metric)
	hub.IssueTicket()
	hub.IssueTicket()
	if got := metricValue(t, metric.LiveTicketsIssued); got != 2 {
		t.Fatalf("issued tickets = %v, want 2", got)
	}
}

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
