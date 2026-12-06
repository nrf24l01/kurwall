package grpcapi

import (
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/rs/zerolog"

	"github.com/kurwall/kurwall/gen/kurwall/v1"
	"github.com/kurwall/kurwall/internal/coordinator/metrics"
)

func TestAgentsConnectedTracksRegisterRemoveAndClose(t *testing.T) {
	metric := metrics.New("test")
	hub := NewHub(nil, zerolog.Nop(), metric)

	first := hub.register("node-a")
	if got := metricValue(t, metric.AgentsConnected); got != 1 {
		t.Fatalf("agents connected after first register = %v, want 1", got)
	}

	hub.register("node-b")
	if got := metricValue(t, metric.AgentsConnected); got != 2 {
		t.Fatalf("agents connected after second register = %v, want 2", got)
	}

	if !hub.remove("node-a", first) {
		t.Fatal("remove did not delete the current session")
	}
	if got := metricValue(t, metric.AgentsConnected); got != 1 {
		t.Fatalf("agents connected after remove = %v, want 1", got)
	}

	hub.Close()
	if got := metricValue(t, metric.AgentsConnected); got != 0 {
		t.Fatalf("agents connected after Close = %v, want 0", got)
	}
}

func TestSessionEnqueueOverflowIncrementsCounter(t *testing.T) {
	metric := metrics.New("test")
	sess := &session{
		out:     make(chan *kurwallv1.CoordinatorResponse),
		done:    make(chan struct{}),
		metrics: metric,
	}

	if sess.enqueue(&kurwallv1.CoordinatorResponse{}) {
		t.Fatal("enqueue succeeded on a full session")
	}
	select {
	case <-sess.done:
	default:
		t.Fatal("overflow did not close the session")
	}
	if got := metricValue(t, metric.AgentSessionOverflow); got != 1 {
		t.Fatalf("session overflow = %v, want 1", got)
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
	t.Fatal("metric is not a counter or gauge")
	return 0
}
