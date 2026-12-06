package config

import "testing"

func TestMetricsDefaultsAndEnv(t *testing.T) {
	cfg := Default()
	if cfg.Server.MetricsAddr != ":9100" {
		t.Fatalf("default metrics_addr = %q, want :9100", cfg.Server.MetricsAddr)
	}
	if cfg.Server.MetricsToken != "" {
		t.Fatalf("default metrics_token = %q, want empty", cfg.Server.MetricsToken)
	}

	t.Setenv("KURWALL_METRICS_ADDR", "127.0.0.1:9200")
	t.Setenv("KURWALL_METRICS_TOKEN", "secret")
	applyEnv(&cfg)
	if cfg.Server.MetricsAddr != "127.0.0.1:9200" {
		t.Fatalf("metrics_addr = %q, want 127.0.0.1:9200", cfg.Server.MetricsAddr)
	}
	if cfg.Server.MetricsToken != "secret" {
		t.Fatalf("metrics_token = %q, want secret", cfg.Server.MetricsToken)
	}
}

func TestMetricsAddrEnvCanDisable(t *testing.T) {
	cfg := Default()
	cfg.TLS.Enabled = false
	cfg.TLS.RequireClientCert = false
	t.Setenv("KURWALL_METRICS_ADDR", "")
	applyEnv(&cfg)
	if cfg.Server.MetricsAddr != "" {
		t.Fatalf("metrics_addr = %q, want empty", cfg.Server.MetricsAddr)
	}
	if err := Validate(&cfg); err != nil {
		t.Fatalf("Validate with disabled metrics = %v", err)
	}
}

func TestValidateMetricsAddr(t *testing.T) {
	cases := []struct {
		value   string
		wantErr bool
	}{
		{value: "", wantErr: false},
		{value: ":9100", wantErr: false},
		{value: "127.0.0.1:9100", wantErr: false},
		{value: "9100", wantErr: true},
		{value: ":0", wantErr: true},
		{value: ":70000", wantErr: true},
		{value: ":notaport", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			cfg := Default()
			cfg.TLS.Enabled = false
			cfg.TLS.RequireClientCert = false
			cfg.Server.MetricsAddr = tc.value
			err := Validate(&cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate(%q) error = %v, wantErr %v", tc.value, err, tc.wantErr)
			}
		})
	}
}
