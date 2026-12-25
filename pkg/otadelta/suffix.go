package otadelta

// suffixArray returns the len(data)+1 sorted suffixes of data, the empty one
// first, by induced sorting (SA-IS). Its time stays linear on the long runs of
// identical bytes found in firmware images.
func suffixArray(data []byte) []int32 {
	s := make([]int32, len(data)+1)
	for i, c := range data {
		s[i] = int32(c) + 1
	}
	return inducedSort(s, 257)
}

// inducedSort sorts the suffixes of s, whose last value is a unique minimum 0
// and whose values are below alphabet.
func inducedSort(s []int32, alphabet int) []int32 {
	n := len(s)
	sa := make([]int32, n)
	if n == 1 {
		return sa
	}
	small := make([]bool, n) // suffix i sorts before suffix i+1
	small[n-1] = true
	for i := n - 2; i >= 0; i-- {
		small[i] = s[i] < s[i+1] || (s[i] == s[i+1] && small[i+1])
	}
	leftmost := func(i int32) bool { return i > 0 && small[i] && !small[i-1] }
	counts := make([]int32, alphabet)
	for _, c := range s {
		counts[c]++
	}
	bucket := make([]int32, alphabet)
	starts := func() {
		var sum int32
		for c, k := range counts {
			bucket[c] = sum
			sum += k
		}
	}
	ends := func() {
		var sum int32
		for c, k := range counts {
			sum += k
			bucket[c] = sum
		}
	}
	induce := func(sorted []int32) {
		for i := range sa {
			sa[i] = -1
		}
		ends()
		for i := len(sorted) - 1; i >= 0; i-- {
			c := s[sorted[i]]
			bucket[c]--
			sa[bucket[c]] = sorted[i]
		}
		starts()
		for i := range sa {
			if j := sa[i] - 1; j >= 0 && !small[j] {
				sa[bucket[s[j]]] = j
				bucket[s[j]]++
			}
		}
		ends()
		for i := n - 1; i >= 0; i-- {
			if j := sa[i] - 1; j >= 0 && small[j] {
				bucket[s[j]]--
				sa[bucket[s[j]]] = j
			}
		}
	}
	var positions []int32
	for i := range int32(n) {
		if leftmost(i) {
			positions = append(positions, i)
		}
	}
	induce(positions)

	// Name the sorted LMS substrings, then order equal ones by recursion.
	names := make([]int32, n)
	for i := range names {
		names[i] = -1
	}
	var name, previous int32 = -1, -1
	for _, i := range sa {
		if !leftmost(i) {
			continue
		}
		if previous < 0 || !sameSubstring(s, small, leftmost, previous, i) {
			name++
		}
		names[i], previous = name, i
	}
	reduced := make([]int32, 0, len(positions))
	for _, i := range positions {
		reduced = append(reduced, names[i])
	}
	order := make([]int32, len(positions))
	if int(name)+1 == len(positions) {
		for i, c := range reduced {
			order[c] = int32(i)
		}
	} else {
		order = inducedSort(reduced, int(name)+1)
	}
	sorted := make([]int32, len(order))
	for i, j := range order {
		sorted[i] = positions[j]
	}
	induce(sorted)
	return sa
}

func sameSubstring(s []int32, small []bool, leftmost func(int32) bool, a, b int32) bool {
	n := int32(len(s))
	for i := int32(0); a+i < n && b+i < n; i++ {
		if s[a+i] != s[b+i] || small[a+i] != small[b+i] {
			return false
		}
		if i > 0 && (leftmost(a+i) || leftmost(b+i)) {
			return leftmost(a+i) && leftmost(b+i)
		}
	}
	return false
}
