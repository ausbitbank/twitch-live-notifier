package main

import "testing"

func TestUpdateRestartEnvHelpers(t *testing.T) {
	t.Setenv(updateRestartWaitEnv, "1")
	t.Setenv(updateRestartParentEnv, "42")
	if !updateRestartWaitRequested() || updateRestartParentPID() != 42 {
		t.Fatal("restart env helpers did not read the environment")
	}
	t.Setenv(updateRestartWaitEnv, "0")
	if updateRestartWaitRequested() {
		t.Fatal("zero restart marker was treated as requested")
	}
}
