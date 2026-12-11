package config

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(mapLookup(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	want := Config{
		ClickHouse: ClickHouse{
			Addr:       "localhost:9000",
			AdminUser:  "admin",
			AppUser:    "slo_app",
			ReaderUser: "slo_reader",
		},
		SourceDatabases:  []string{"logs"},
		RawRetention:     35 * 24 * time.Hour,
		RollupInterval:   time.Minute,
		RollupDelay:      time.Minute,
		RollupOverlap:    5 * time.Minute,
		BackfillChunk:    24 * time.Hour,
		BackfillBudget:   40 * time.Second,
		APIListenAddr:    ":8080",
		APICORSOrigins:   []string{"http://localhost:5173"},
		WorkerListenAddr: ":8081",
		LogLevel:         slog.LevelInfo,
	}
	assertConfig(t, cfg, want)
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := LoadFrom(mapLookup(map[string]string{
		EnvClickHouseAddr:          "clickhouse:9000",
		EnvClickHouseAdminUser:     "root",
		EnvClickHouseAdminPassword: "a",
		EnvAppUser:                 "app",
		EnvAppPassword:             "b",
		EnvReaderUser:              "reader",
		EnvReaderPassword:          "c",
		EnvSourceDatabases:         " logs, metrics ,,traces",
		EnvRawRetention:            "7d",
		EnvRollupInterval:          "30s",
		EnvRollupDelay:             "2m",
		EnvRollupOverlap:           "10m",
		EnvBackfillChunk:           "12h",
		EnvBackfillBudget:          "1m30s",
		EnvAPIListenAddr:           "127.0.0.1:9999",
		EnvAPICORSOrigins:          "http://a.test,http://b.test",
		EnvWorkerListenAddr:        ":9998",
		EnvLogLevel:                "debug",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	want := Config{
		ClickHouse: ClickHouse{
			Addr:           "clickhouse:9000",
			AdminUser:      "root",
			AdminPassword:  "a",
			AppUser:        "app",
			AppPassword:    "b",
			ReaderUser:     "reader",
			ReaderPassword: "c",
		},
		SourceDatabases:  []string{"logs", "metrics", "traces"},
		RawRetention:     7 * 24 * time.Hour,
		RollupInterval:   30 * time.Second,
		RollupDelay:      2 * time.Minute,
		RollupOverlap:    10 * time.Minute,
		BackfillChunk:    12 * time.Hour,
		BackfillBudget:   90 * time.Second,
		APIListenAddr:    "127.0.0.1:9999",
		APICORSOrigins:   []string{"http://a.test", "http://b.test"},
		WorkerListenAddr: ":9998",
		LogLevel:         slog.LevelDebug,
	}
	assertConfig(t, cfg, want)
}

func TestLoadEmptyValuesUseDefaults(t *testing.T) {
	cfg, err := LoadFrom(mapLookup(map[string]string{EnvClickHouseAddr: "  ", EnvRawRetention: ""}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.ClickHouse.Addr != "localhost:9000" || cfg.RawRetention != 35*24*time.Hour {
		t.Fatalf("empty values should fall back to defaults, got %q %v", cfg.ClickHouse.Addr, cfg.RawRetention)
	}
}

func TestLoadReportsAllErrors(t *testing.T) {
	_, err := LoadFrom(mapLookup(map[string]string{
		EnvRawRetention:    "forever",
		EnvRollupInterval:  "0s",
		EnvLogLevel:        "loud",
		EnvSourceDatabases: ",",
	}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, key := range []string{EnvRawRetention, EnvRollupInterval, EnvLogLevel, EnvSourceDatabases} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not mention %s", err, key)
		}
	}
}

func TestLoadFromProcessEnv(t *testing.T) {
	t.Setenv(EnvRollupDelay, "3m")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RollupDelay != 3*time.Minute {
		t.Fatalf("RollupDelay = %v, want 3m", cfg.RollupDelay)
	}
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{in: "35d", want: 35 * 24 * time.Hour},
		{in: "0d", want: 0},
		{in: "1h30m", want: 90 * time.Minute},
		{in: " 40s ", want: 40 * time.Second},
		{in: "1.5d", wantErr: true},
		{in: "-1d", wantErr: true},
		{in: "d", wantErr: true},
		{in: "", wantErr: true},
		{in: "10", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ParseDuration(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseDuration(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseDuration(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func assertConfig(t *testing.T, got, want Config) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("config mismatch:\n got  %+v\n want %+v", got, want)
	}
}
