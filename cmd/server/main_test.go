package main

import (
	"testing"
	"time"
)

func TestParseServerOptions(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    string
		wantErr bool
	}{
		{name: "default", args: nil, want: ""},
		{name: "equals form", args: []string{"-hl-base-url=http://127.0.0.1:18081"}, want: "http://127.0.0.1:18081"},
		{name: "space form with slash", args: []string{"-hl-base-url", "http://host.docker.internal:18081/"}, want: "http://host.docker.internal:18081"},
		{name: "double dash", args: []string{"--hl-base-url=https://mock.example"}, want: "https://mock.example"},
		{name: "invalid url", args: []string{"-hl-base-url=ftp://bad"}, wantErr: true},
		{name: "unknown flag", args: []string{"-nope"}, wantErr: true},
		{name: "unexpected positional", args: []string{"serve"}, wantErr: true},
		{name: "pacer flag", args: []string{"-hl-live-pacer=1ms"}, want: ""},
		{name: "pacer too small", args: []string{"-hl-live-pacer=0s"}, wantErr: true},
		{name: "pacer too large", args: []string{"-hl-live-pacer=11s"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseServerOptions(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.HLBaseURL != tc.want {
				t.Fatalf("HLBaseURL = %q, want %q", got.HLBaseURL, tc.want)
			}
		})
	}
}

func TestParseServerOptions_PacerDefaultAndOverride(t *testing.T) {
	opts, err := parseServerOptions(nil)
	if err != nil {
		t.Fatalf("default: %v", err)
	}
	if opts.HLLivePacer != 200*time.Millisecond {
		t.Fatalf("default pacer = %s, want 200ms", opts.HLLivePacer)
	}
	opts, err = parseServerOptions([]string{"-hl-live-pacer", "1ms"})
	if err != nil {
		t.Fatalf("override: %v", err)
	}
	if opts.HLLivePacer != time.Millisecond {
		t.Fatalf("override pacer = %s, want 1ms", opts.HLLivePacer)
	}
}
