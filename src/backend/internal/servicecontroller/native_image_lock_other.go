//go:build !linux

package servicecontroller

import (
	"context"
	"errors"
)

func LockManagedNativeImages(context.Context) (func(), error) {
	return nil, errors.New("native image coordination requires Linux")
}

func LockNativeImages(context.Context) (func(), error) {
	return nil, errors.New("native image coordination requires Linux")
}
