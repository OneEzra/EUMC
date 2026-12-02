package main

import (
	"context"
	"strings"
	"testing"
)

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "0.1.0", true},
		{"v0.1.0", "0.1.0", false},
		{"v0.1.0", "0.2.0", false},
		{"v0.10.0", "0.9.9", true},
		{"v1.0", "0.9.9", true},
		{"v0.2.0-beta", "0.1.0", true},
		{"latest", "0.1.0", false},
		{"", "0.1.0", false},
	}
	for _, c := range cases {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestAllowedDownload(t *testing.T) {
	ok := []string{
		"https://github.com/OneEzra/EUMC/releases/download/v0.2.0/VideoSecurityLookup-v0.2.0-windows.zip",
		"https://objects.githubusercontent.com/github-production-release-asset/x",
	}
	bad := []string{
		"http://github.com/x",                 // not https
		"https://github.com.evil.example/x",   // look-alike host
		"https://evilgithubusercontent.com/x", // no dot before the suffix
		"https://example.com/x",
		"file:///C:/x.zip",
	}
	for _, u := range ok {
		if !allowedDownload(u) {
			t.Errorf("should allow %s", u)
		}
	}
	for _, u := range bad {
		if allowedDownload(u) {
			t.Errorf("should refuse %s", u)
		}
	}
}

func TestExpectedSHA256(t *testing.T) {
	h := strings.Repeat("ab", 32)
	got, err := expectedSHA256(context.Background(), updateInfo{digest: "sha256:" + strings.ToUpper(h)})
	if err != nil || got != h {
		t.Fatalf("digest: got %q, %v", got, err)
	}
	if _, err := expectedSHA256(context.Background(), updateInfo{digest: "md5:1234"}); err == nil {
		t.Fatal("a release without a SHA-256 must not be installable")
	}
}
