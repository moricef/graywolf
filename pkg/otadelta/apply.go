package otadelta

import "errors"

var errPatch = errors.New("invalid patch")

// Apply rebuilds the final image, with every read and write bounded. Graywolf
// runs it on each patch it creates before offering it.
func Apply(from, patch []byte) ([]byte, error) {
	if len(patch) == 0 || patch[0] != 0 {
		return nil, errPatch
	}
	r := reader{patch[1:]}
	size, err := r.size()
	if err != nil || size <= 0 || size > MaxImage {
		return nil, errPatch
	}
	if format, err := r.size(); err != nil || format != 0 {
		return nil, errPatch
	}
	to := make([]byte, 0, size)
	pos := 0
	for len(to) < size {
		diff, err := r.block(size - len(to))
		if err != nil || pos < 0 || pos > len(from) || len(diff) > len(from)-pos {
			return nil, errPatch
		}
		for i, c := range diff {
			to = append(to, c+from[pos+i])
		}
		extra, err := r.block(size - len(to))
		if err != nil {
			return nil, errPatch
		}
		to = append(to, extra...)
		move, err := r.size()
		if err != nil || move > MaxImage || move < -MaxImage {
			return nil, errPatch
		}
		// An empty diff and extra only moves in the base; the patch length
		// still bounds this loop.
		pos += len(diff) + move
	}
	if len(r.b) != 0 {
		return nil, errPatch
	}
	return to, nil
}

type reader struct{ b []byte }

func (r *reader) size() (int, error) {
	value, shift, negative := 0, 0, false
	for i := 0; ; i++ {
		if len(r.b) == 0 || i == 5 {
			return 0, errPatch
		}
		c := r.b[0]
		r.b = r.b[1:]
		if i == 0 {
			value, shift, negative = int(c&0x3f), 6, c&0x40 != 0
		} else {
			value |= int(c&0x7f) << shift
			shift += 7
		}
		if c&0x80 == 0 {
			break
		}
	}
	if negative {
		value = -value
	}
	return value, nil
}

func (r *reader) block(limit int) ([]byte, error) {
	n, err := r.size()
	if err != nil || n < 0 || n > limit || n > len(r.b) {
		return nil, errPatch
	}
	b := r.b[:n]
	r.b = r.b[n:]
	return b, nil
}
