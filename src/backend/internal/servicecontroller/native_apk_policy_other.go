//go:build !linux

package servicecontroller

import "errors"

func VerifyNativeV2ReleaseTrust() error { return errors.New("P4_RELEASE_REPOSITORY_TRUST_UNAVAILABLE") }

type nativeAPKPreparationPolicy struct{}
