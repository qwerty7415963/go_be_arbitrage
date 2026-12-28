package database

import (
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/config"
)

func TestBuildPoolConfig_SetsFields(t *testing.T) {
	cfg := config.DatabaseConfig{
		Host:            "localhost",
		Port:            5432,
		User:            "u",
		Password:        "p",
		Name:            "db",
		SSLMode:         "disable",
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: 5 * time.Minute,
		ConnMaxIdleTime: 5 * time.Minute,
		StatementTimeout: 30 * time.Second,
		LockTimeout:     10 * time.Second,
	}
	pc, err := buildPoolConfig(cfg)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if pc.MaxConns != 20 {
		t.Errorf("MaxConns = %d, want 20", pc.MaxConns)
	}
	if pc.MinConns != 5 {
		t.Errorf("MinConns = %d, want 5", pc.MinConns)
	}
	if pc.MaxConnLifetime != 5*time.Minute {
		t.Errorf("MaxConnLifetime = %v", pc.MaxConnLifetime)
	}
	if pc.MaxConnIdleTime != 5*time.Minute {
		t.Errorf("MaxConnIdleTime = %v", pc.MaxConnIdleTime)
	}
	if got := pc.ConnConfig.RuntimeParams["statement_timeout"]; got != "30000" {
		t.Errorf("statement_timeout = %q, want 30000", got)
	}
	if got := pc.ConnConfig.RuntimeParams["lock_timeout"]; got != "10000" {
		t.Errorf("lock_timeout = %q, want 10000", got)
	}
}

func TestBuildPoolConfig_ZeroTimeoutsAbsent(t *testing.T) {
	cfg := config.DatabaseConfig{
		Host:            "localhost",
		Port:            5432,
		User:            "u",
		Password:        "p",
		Name:            "db",
		SSLMode:         "disable",
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: 5 * time.Minute,
		ConnMaxIdleTime: 0,
		StatementTimeout: 0,
		LockTimeout:     0,
	}
	pc, err := buildPoolConfig(cfg)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if pc.MaxConnIdleTime != 30*time.Minute {
		t.Errorf("MaxConnIdleTime = %v, want 30m default", pc.MaxConnIdleTime)
	}
	if _, ok := pc.ConnConfig.RuntimeParams["statement_timeout"]; ok {
		t.Errorf("statement_timeout should be absent")
	}
	if _, ok := pc.ConnConfig.RuntimeParams["lock_timeout"]; ok {
		t.Errorf("lock_timeout should be absent")
	}
	if _, ok := pc.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"]; ok {
		t.Errorf("idle_in_transaction_session_timeout must not be set by app")
	}
}

func TestBuildPoolConfig_NoIdleInTransactionTimeout(t *testing.T) {
	cfg := config.DatabaseConfig{
		Host:            "localhost",
		Port:            5432,
		User:            "u",
		Password:        "p",
		Name:            "db",
		SSLMode:         "disable",
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: 5 * time.Minute,
		ConnMaxIdleTime: 5 * time.Minute,
		StatementTimeout: 30 * time.Second,
		LockTimeout:     10 * time.Second,
	}
	pc, err := buildPoolConfig(cfg)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if _, ok := pc.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"]; ok {
		t.Errorf("idle_in_transaction_session_timeout must not be set by app")
	}
}

func TestBuildPoolConfig_InvalidConfig(t *testing.T) {
	cfg := config.DatabaseConfig{
		Host:     "localhost",
		Port:     0,
		User:     "u",
		Password: "p",
		Name:     "db",
		SSLMode:  "disable",
	}
	_, err := buildPoolConfig(cfg)
	if err == nil {
		t.Error("expected error for invalid config")
	}
}


