//go:build !windows && !darwin

package main

import (
	"fmt"
)

func applyPlatformUpdate(plan updatePlan) (applyResult, error) {
	switch plan.Mode {
	case installModeInPlace, installModeAppImage:
		return applyInPlaceUpdate(plan)
	default:
		return applyResult{}, fmt.Errorf("automatic updates are not supported in %s mode", plan.Mode)
	}
}
