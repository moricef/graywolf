package radioota

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
)

// deflatePages builds the container the firmware's page_inflater.h reads: for
// each 4096-byte page of the image, a big-endian 16-bit length, then that page
// as raw deflate. Pages are independent, so an interrupted transfer resumes.
func deflatePages(image []byte) ([]byte, error) {
	var out, page bytes.Buffer
	w, err := flate.NewWriter(&page, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	for start := 0; start < len(image); start += 4096 {
		page.Reset()
		w.Reset(&page)
		if _, err = w.Write(image[start:min(start+4096, len(image))]); err != nil {
			return nil, err
		}
		if err = w.Close(); err != nil {
			return nil, err
		}
		if page.Len() > 4096+64 {
			return nil, errors.New("page does not fit a container record")
		}
		out.Write(binary.BigEndian.AppendUint16(nil, uint16(page.Len())))
		out.Write(page.Bytes())
	}
	return out.Bytes(), nil
}
