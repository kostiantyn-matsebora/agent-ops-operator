package main

import "testing"

func TestEnvOr(t *testing.T) {
	t.Setenv("FRONTEND_TEST_KEY", "")
	if envOr("FRONTEND_TEST_KEY", "d") != "d" {
		t.Fatal("an empty value must fall back")
	}
	t.Setenv("FRONTEND_TEST_KEY", "v")
	if envOr("FRONTEND_TEST_KEY", "d") != "v" {
		t.Fatal("a set value must win")
	}
}

func TestRunRefusesARelativeBackend(t *testing.T) {
	t.Setenv("CONSOLE_BACKEND_URL", "backend:8080")
	if run() == nil {
		t.Fatal("a relative backend URL must fail fast")
	}
}
