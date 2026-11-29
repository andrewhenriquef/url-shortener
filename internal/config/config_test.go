package config

import "testing"

func TestLoadDefaults(t *testing.T) {
	t.Setenv("HTTP_ADDR", "")
	t.Setenv("METRICS_ADDR", "")

	got := Load()

	if got.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want %q", got.HTTPAddr, ":8080")
	}
	if got.MetricsAddr != ":9090" {
		t.Errorf("MetricsAddr = %q, want %q", got.MetricsAddr, ":9090")
	}
}

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("HTTP_ADDR", ":1234")
	t.Setenv("METRICS_ADDR", ":5678")

	got := Load()

	if got.HTTPAddr != ":1234" {
		t.Errorf("HTTPAddr = %q, want %q", got.HTTPAddr, ":1234")
	}
	if got.MetricsAddr != ":5678" {
		t.Errorf("MetricsAddr = %q, want %q", got.MetricsAddr, ":5678")
	}
}

func TestLoadUsesDefaultForUnsetAddress(t *testing.T) {
	t.Run("http only", func(t *testing.T) {
		t.Setenv("HTTP_ADDR", ":1234")
		t.Setenv("METRICS_ADDR", "")

		got := Load()

		if got.HTTPAddr != ":1234" {
			t.Errorf("HTTPAddr = %q, want %q", got.HTTPAddr, ":1234")
		}
		if got.MetricsAddr != ":9090" {
			t.Errorf("MetricsAddr = %q, want %q", got.MetricsAddr, ":9090")
		}
	})

	t.Run("metrics only", func(t *testing.T) {
		t.Setenv("HTTP_ADDR", "")
		t.Setenv("METRICS_ADDR", ":5678")

		got := Load()

		if got.HTTPAddr != ":8080" {
			t.Errorf("HTTPAddr = %q, want %q", got.HTTPAddr, ":8080")
		}
		if got.MetricsAddr != ":5678" {
			t.Errorf("MetricsAddr = %q, want %q", got.MetricsAddr, ":5678")
		}
	})
}
