package otadelta

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	pageSize  = 4096
	maxRecord = pageSize + 64 // PageInflater::MAX_RECORD, without the length
)

// Pack stores a patch in the station's page container.
func Pack(patch []byte) ([]byte, error) {
	var out, page bytes.Buffer
	w, err := flate.NewWriter(&page, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	for start := 0; start < len(patch); start += pageSize {
		page.Reset()
		w.Reset(&page)
		if _, err = w.Write(patch[start:min(start+pageSize, len(patch))]); err != nil {
			return nil, err
		}
		if err = w.Close(); err != nil {
			return nil, err
		}
		if page.Len() > maxRecord {
			return nil, errors.New("compressed page too large")
		}
		out.Write(binary.BigEndian.AppendUint16(nil, uint16(page.Len())))
		out.Write(page.Bytes())
	}
	return out.Bytes(), nil
}

// Unpack is the inverse of Pack. Every page but the last must be full.
func Unpack(container []byte) ([]byte, error) {
	var patch []byte
	for len(container) > 0 {
		if len(patch)%pageSize != 0 {
			return nil, errors.New("short page inside the container")
		}
		if len(container) < 2 {
			return nil, errors.New("truncated container")
		}
		n := int(binary.BigEndian.Uint16(container))
		if n == 0 || n > maxRecord || 2+n > len(container) {
			return nil, errors.New("invalid page length")
		}
		page, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(container[2:2+n])), pageSize+1))
		if err != nil {
			return nil, fmt.Errorf("page: %w", err)
		}
		if len(page) == 0 || len(page) > pageSize {
			return nil, errors.New("invalid page size")
		}
		patch, container = append(patch, page...), container[2+n:]
	}
	return patch, nil
}
