//go:build !linux || android

package blegatt

import (
	"context"
	"errors"
	"io"
)

func Open(context.Context, string, bool) (io.ReadWriteCloser, error) {
	return nil, errors.New("BLE GATT radio interfaces require Linux with BlueZ")
}
