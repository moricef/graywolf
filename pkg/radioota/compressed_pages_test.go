package radioota

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
)

// Half text, half noise: records of different sizes that span several pages.
func mixedImage(size int) []byte {
	image := make([]byte, size)
	rand.New(rand.NewSource(7)).Read(image)
	for i := range image {
		if i/1000%2 == 0 {
			image[i] = byte(i / 1000)
		}
	}
	image[0] = 0xe9
	return image
}

func TestDeflatePages(t *testing.T) {
	for _, size := range []int{1, 4096, 4097, 70001} {
		image := mixedImage(size)
		container, err := deflatePages(image)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := inflatePages(container, uint32(size)); err != nil || !bytes.Equal(got, image) {
			t.Fatal(size, err)
		}
	}
	noise := make([]byte, 9000)
	rand.New(rand.NewSource(1)).Read(noise)
	if _, err := deflatePages(noise); err != nil {
		t.Fatal("incompressible pages must still fit their record", err)
	}
}

func TestCompressedTransfer(t *testing.T) {
	for _, relay := range []string{"", "F4MLV-10"} {
		for _, mode := range []string{"", "hole", "query-timeout", "rewind", "old-firmware", "depot", "noise"} {
			t.Run(relay+"/"+mode, func(t *testing.T) {
				p := newFakeOTA(0x54474732)
				p.relay, p.image = relay, mixedImage(30000)
				p.inflates = mode != "old-firmware"
				p.fault = mode
				if p.rewinds = mode == "rewind"; p.rewinds {
					// The link is lost on the third page.
					p.fault = ""
					left := 8
					if relay != "" {
						left = 2
					}
					p.loseAnswers = func(int) bool {
						if p.committed < 8192 || left == 0 {
							return false
						}
						left--
						return true
					}
				}
				args := nativeArgs(t, p)
				if mode == "noise" {
					p.image = make([]byte, 30000)
					rand.New(rand.NewSource(1)).Read(p.image)
					args = nativeArgs(t, p)
				}
				if mode == "depot" {
					args = append(args, "--depot-slot", "1")
				}
				var out bytes.Buffer
				if err := runNative(args, &out, func(string) (otaPort, error) { return p, nil }, p.clock); err != nil {
					t.Fatal(err, out.String())
				}
				log := out.String()
				compressed := mode != "old-firmware" && mode != "noise"
				if strings.Contains(log, `"event":"compressed"`) != compressed || compressed == (len(p.received) == len(p.image)) {
					t.Fatal("compression", compressed, len(p.received), log)
				}
				if compressed && mode != "depot" && (p.activateOffset != uint32(len(p.received)) || !strings.Contains(log, "post_install_verified")) {
					t.Fatal("activation offset", p.activateOffset, len(p.received))
				}
				if (mode == "rewind" || mode == "query-timeout") != strings.Contains(log, "link_recovered") {
					t.Fatal("link recovery", log)
				}
			})
		}
	}
}
