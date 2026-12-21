package config

import "testing"

func TestNormalizeHLBaseURL(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty uses default", in: "", want: ""},
		{name: "https", in: "https://api.hyperliquid.xyz", want: "https://api.hyperliquid.xyz"},
		{name: "trims spaces and slash", in: "  http://127.0.0.1:18081/ ", want: "http://127.0.0.1:18081"},
		{name: "path preserved", in: "http://host.docker.internal:18081/mock/", want: "http://host.docker.internal:18081/mock"},
		{name: "rejects ftp", in: "ftp://example.com", wantErr: true},
		{name: "rejects no host", in: "http://", wantErr: true},
		{name: "rejects garbage", in: "::not-a-url", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeHLBaseURL(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidate_HLBaseURL(t *testing.T) {
	cfg := &Config{
		Server:    ServerConfig{Port: 8080, Mode: "debug"},
		Database:  DatabaseConfig{Host: "localhost", Name: "arbitrage_test"},
		Auth:      AuthConfig{JWTSecret: "0123456789abcdef0123456789abcdef"},
		HLBaseURL: "http://127.0.0.1:18081/",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if cfg.HLBaseURL != "http://127.0.0.1:18081" {
		t.Fatalf("normalized = %q", cfg.HLBaseURL)
	}
	cfg.HLBaseURL = "not-a-url"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid HL base url error")
	}
}
