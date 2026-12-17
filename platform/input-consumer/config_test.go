package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadConfigDefaults(t *testing.T) {
	t.Parallel()
	c, err := loadConfig(env(map[string]string{envControlURL: "http://127.0.0.1:8099/", envConvo: "c1", envPod: "pod-1"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.controlURL != "http://127.0.0.1:8099" || c.runAPI != "127.0.0.1:8090" ||
		c.runTimeout != time.Hour || c.idleTTL != 10*time.Minute || c.consumer != "pod-1" {
		t.Fatalf("config %+v", c)
	}
}

func TestLoadConfigReadsTheRuntimeEnvironment(t *testing.T) {
	t.Parallel()
	c, err := loadConfig(env(map[string]string{
		envControlURL: "http://m", envConvo: "c1", envPod: "p", envRunAPI: "127.0.0.1:9000",
		envRunTimeout: "1500", envIdleTTL: "3",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.runAPI != "127.0.0.1:9000" || c.runTimeout != 1500*time.Millisecond || c.idleTTL != 3*time.Minute {
		t.Fatalf("config %+v", c)
	}
	if s := c.settings(); s.ReportTries != 60 || s.ReportDelay != 10*time.Second {
		t.Fatalf("report budget %+v is not the runtimes' sixty tries ten seconds apart", s)
	}
}

func TestLoadConfigRefusesWhatCannotRun(t *testing.T) {
	t.Parallel()
	full := map[string]string{envControlURL: "http://m", envConvo: "c1", envPod: "p"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range full {
			m[a] = b
		}
		m[k] = v
		return m
	}
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no control url", with(envControlURL, ""), envControlURL},
		{"no conversation", with(envConvo, ""), envConvo},
		{"no consumer identity", with(envPod, ""), envPod},
		{"a run timeout that is not a number", with(envRunTimeout, "soon"), envRunTimeout},
		{"a zero run timeout", with(envRunTimeout, "0"), envRunTimeout},
		{"a negative idle limit", with(envIdleTTL, "-1"), envIdleTTL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := loadConfig(env(tc.env))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to name %s", err, tc.want)
			}
		})
	}
	if _, err := loadConfig(env(nil)); !errors.Is(err, errMissingEnv) {
		t.Fatalf("err = %v", err)
	}
}
