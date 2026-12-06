package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	dto "github.com/prometheus/client_model/go"

	"github.com/kurwall/kurwall/internal/coordinator/auth"
	"github.com/kurwall/kurwall/internal/coordinator/metrics"
)

type denyAuth struct{}

func (denyAuth) Authenticate(context.Context, string, string) (auth.Identity, error) {
	return auth.Identity{}, auth.ErrUnauthorized
}

func (denyAuth) CheckCSRF(auth.Identity, string) bool { return false }

func TestMetricsUsesMatchedRoute(t *testing.T) {
	metric := metrics.New("test")
	e := echo.New()
	e.Use(Metrics(metric))
	e.GET("/nodes/:id", func(c echo.Context) error {
		return c.NoContent(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nodes/node-42", nil))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	if got := metricValue(t, metric.HTTPRequests.WithLabelValues("/nodes/:id", http.MethodGet, "204")); got != 1 {
		t.Fatalf("matched route count = %v, want 1", got)
	}
	if got := metricValue(t, metric.HTTPRequests.WithLabelValues("/nodes/node-42", http.MethodGet, "204")); got != 0 {
		t.Fatalf("raw path count = %v, want 0", got)
	}
}

func TestMetricsRecordsUnmatchedRoute(t *testing.T) {
	metric := metrics.New("test")
	e := echo.New()
	e.Use(Metrics(metric))

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/does/not/exist", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if got := metricValue(t, metric.HTTPRequests.WithLabelValues("unmatched", http.MethodPost, "404")); got != 1 {
		t.Fatalf("unmatched route count = %v, want 1", got)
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

func TestAuthFailuresAreCounted(t *testing.T) {
	metric := metrics.New("test")
	e := echo.New()
	e.Use(Auth(denyAuth{}, metric))
	e.GET("/api/v1/private", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})

	cases := []struct {
		name   string
		header string
		reason string
	}{
		{name: "missing", reason: "missing"},
		{name: "invalid", header: "Bearer wrong", reason: "invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/private", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			e.ServeHTTP(httptest.NewRecorder(), req)
			if got := metricValue(t, metric.HTTPAuthFailures.WithLabelValues(tc.reason)); got != 1 {
				t.Fatalf("%s auth failures = %v, want 1", tc.reason, got)
			}
		})
	}
}

func TestRequireAdminFailureIsCounted(t *testing.T) {
	metric := metrics.New("test")
	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			identity := auth.Identity{UserID: "user-1", Role: auth.RoleViewer}
			c.SetRequest(c.Request().WithContext(auth.WithIdentity(c.Request().Context(), identity)))
			return next(c)
		}
	})
	e.Use(RequireAdmin(metric))
	e.GET("/admin", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})

	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin", nil))
	if got := metricValue(t, metric.HTTPAuthFailures.WithLabelValues("forbidden")); got != 1 {
		t.Fatalf("forbidden failures = %v, want 1", got)
	}
}
