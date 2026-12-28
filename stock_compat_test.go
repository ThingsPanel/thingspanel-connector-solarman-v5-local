package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestStockOperatorCIDRPatternAndRuntimeGuard(t *testing.T) {
	for _, file := range []string{"plugin-catalog-entry.example.json", "ci/v1410/catalog-entry.json"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var entry struct {
			Env     []string `json:"env"`
			EnvUser map[string]struct {
				Required, Secret bool
				Default, Pattern string
			} `json:"env_user"`
		}
		if err = json.Unmarshal(data, &entry); err != nil {
			t.Fatal(err)
		}
		spec, ok := entry.EnvUser["SOLARMAN_ALLOWED_CIDRS"]
		if !ok || !spec.Required || spec.Secret || spec.Default != "" {
			t.Fatal("CIDR must be explicit operator configuration", file)
		}
		for _, env := range entry.Env {
			if strings.HasPrefix(env, "SOLARMAN_ALLOWED_CIDRS=") {
				t.Fatal("fixed allowlist forbidden", file)
			}
		}
		pattern, err := regexp.Compile("^(?:" + spec.Pattern + ")$")
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"", "0.0.0.0/0", "::/0", "0.0.0.0/00", "not-cidr", "172.31.219.240/32,0.0.0.0/0"} {
			if pattern.MatchString(s) {
				t.Fatalf("invalid input accepted: %s", s)
			}
		}
		for _, s := range []string{"172.31.219.240/32", "2001:db8::1/128", "172.31.219.240/32, 2001:db8::1/128"} {
			if !pattern.MatchString(s) {
				t.Fatalf("explicit CIDR rejected: %s", s)
			}
			nets, err := parseCIDRs(s, true)
			if err != nil || len(nets) == 0 {
				t.Fatalf("runtime rejected valid CIDRs: %s", s)
			}
		}
	}
	// Pattern is a syntactic guard; runtime parser still rejects invalid addresses/ranges.
	for _, s := range []string{"0.0.0.0/0", "::/0", "999.1.1.1/24", "1.2.3.4/128", "2001:db8::/129"} {
		if _, err := parseCIDRs(s, true); err == nil {
			t.Fatalf("runtime allowed invalid CIDR %s", s)
		}
	}
}
