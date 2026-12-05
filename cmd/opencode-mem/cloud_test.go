package main

import (
	"errors"
	"io"
	"testing"
)

func TestCloudServeRefusesExposedAddrWithoutTLS(t *testing.T) {
	c := newRootCmd()
	c.SetArgs([]string{"cloud", "serve", "--addr", "0.0.0.0:0"})
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	err := c.Execute()
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("want a usage error refusing the exposed address, got %v", err)
	}
}

func TestCloudServeRefusesHalfTLSConfig(t *testing.T) {
	c := newRootCmd()
	c.SetArgs([]string{"cloud", "serve", "--addr", "127.0.0.1:0", "--tls-cert", "cert.pem"})
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	err := c.Execute()
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("want a usage error for a half TLS config, got %v", err)
	}
}

func TestCloudAddrIsLoopback(t *testing.T) {
	for _, tc := range []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:8787", true},
		{"[::1]:8787", true},
		{"localhost:8787", true},
		{"0.0.0.0:8787", false},
		{":8787", false},
		{"192.168.1.5:8787", false},
		{"not-an-addr", false},
	} {
		if got := cloudAddrIsLoopback(tc.addr); got != tc.want {
			t.Fatalf("cloudAddrIsLoopback(%q) = %v, want %v", tc.addr, got, tc.want)
		}
	}
}
