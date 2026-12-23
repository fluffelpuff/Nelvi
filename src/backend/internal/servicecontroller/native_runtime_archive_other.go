//go:build !linux

package servicecontroller

import "context"

const nativeRuntimeRecoveryDirectory = "/run/nelvi-native-images/recovery"

func (c *DockerController) loadNativeRuntimeRecovery(context.Context, string, string) error {
	return errNativeRuntimeBaseUnavailable
}
