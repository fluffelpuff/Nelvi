//go:build !linux || !cgo || !nelvi_vp8

package ngs

const motionAvailable = false

func newMotionEncoder(uint32, uint32) (motionEncoder, error) { return nil, errMotion }
