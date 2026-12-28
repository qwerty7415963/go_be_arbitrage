package config

import (
	"strconv"
	"strings"
	"time"
)

// ResolveDBPoolSettings overlays stored app_settings values onto a base
// DatabaseConfig. Missing/invalid/out-of-range keys are ignored and the base
// value is kept. Bounds are duplicated from internal/appsettings (kept here to
// avoid an import cycle); keep them in sync.
const (
	dbPoolMinOpenConns            = 1
	dbPoolMaxOpenConns            = 100
	dbPoolMinIdleConns            = 0
	dbPoolMaxIdleConns            = 100
	dbPoolMinConnMaxIdleTimeSecs  = 0
	dbPoolMaxConnMaxIdleTimeSecs  = 3600
	dbPoolMinStatementTimeoutSecs = 0
	dbPoolMaxStatementTimeoutSecs = 300
	dbPoolMinLockTimeoutSecs      = 0
	dbPoolMaxLockTimeoutSecs      = 120
)

func ResolveDBPoolSettings(base DatabaseConfig, stored map[string]string) DatabaseConfig {
	result := base
	if stored == nil {
		return result
	}

	// MaxOpenConns first so MaxIdleConns can be validated against the
	// effective (possibly overridden) open count.
	if raw, ok := stored["db_max_open_conns"]; ok {
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err == nil && v >= dbPoolMinOpenConns && v <= dbPoolMaxOpenConns {
			result.MaxOpenConns = v
		}
	}
	if raw, ok := stored["db_max_idle_conns"]; ok {
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err == nil && v >= dbPoolMinIdleConns && v <= dbPoolMaxIdleConns && v <= result.MaxOpenConns {
			result.MaxIdleConns = v
		}
	}
	if raw, ok := stored["db_conn_max_idle_time_seconds"]; ok {
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err == nil && v >= dbPoolMinConnMaxIdleTimeSecs && v <= dbPoolMaxConnMaxIdleTimeSecs {
			result.ConnMaxIdleTime = time.Duration(v) * time.Second
		}
	}
	if raw, ok := stored["db_statement_timeout_seconds"]; ok {
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err == nil && v >= dbPoolMinStatementTimeoutSecs && v <= dbPoolMaxStatementTimeoutSecs {
			result.StatementTimeout = time.Duration(v) * time.Second
		}
	}
	if raw, ok := stored["db_lock_timeout_seconds"]; ok {
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err == nil && v >= dbPoolMinLockTimeoutSecs && v <= dbPoolMaxLockTimeoutSecs {
			result.LockTimeout = time.Duration(v) * time.Second
		}
	}
	return result
}