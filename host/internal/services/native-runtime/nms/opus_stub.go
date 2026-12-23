//go:build !linux || !cgo || !nelvi_opus

package nms

import "errors"

func newOpusEncoder() (opusEncoder, error) { return nil, errors.New("NMS Opus encoder not built") }
