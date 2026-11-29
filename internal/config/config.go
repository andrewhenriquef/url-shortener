// Package config reads the listen addresses for the public port and the ops port.
package config

import "os"

// Config holds the public listen address and the ops listen address.
type Config struct {
	HTTPAddr    string
	MetricsAddr string
}

// Load reads HTTP_ADDR and METRICS_ADDR. An empty value uses the default address.
func Load() Config {
	return Config{
		HTTPAddr:    getenv("HTTP_ADDR", ":8080"),
		MetricsAddr: getenv("METRICS_ADDR", ":9090"),
	}
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
