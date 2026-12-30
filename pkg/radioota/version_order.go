package radioota

import (
	"math/big"
	"regexp"
)

var (
	partitionSuffix = regexp.MustCompile(`-P[0-9]+$`)
	versionPart     = regexp.MustCompile(`[0-9]+|[^0-9]`)
)

// olderVersion tells whether a version is certainly older than another one of
// the same series: 4.0.2RXT-OTA2.9 is older than 4.0.2RXT-OTA2.13. Digit runs
// compare as numbers. Different text (another series) is never called older,
// and a final "-P2" names the partition table, not a version. The firmware
// applies the same rule (tools/lora_ota/include/version_order.h).
func olderVersion(candidate, running string) bool {
	a := versionPart.FindAllString(partitionSuffix.ReplaceAllString(candidate, ""), -1)
	b := versionPart.FindAllString(partitionSuffix.ReplaceAllString(running, ""), -1)
	for i := 0; i < len(a) && i < len(b); i++ {
		x, okX := new(big.Int).SetString(a[i], 10)
		y, okY := new(big.Int).SetString(b[i], 10)
		if okX && okY {
			if c := x.Cmp(y); c != 0 {
				return c < 0
			}
		} else if a[i] != b[i] {
			return false
		}
	}
	return false
}
