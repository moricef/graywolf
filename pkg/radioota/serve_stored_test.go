package radioota

import (
	"bytes"
	"strings"
	"testing"
)

// The target lost its power before the confirmation and came back to its old
// image: it still holds the whole new one, and nothing is left to serve.
func TestServedTransferOfAnImageAlreadyStored(t *testing.T) {
	for _, chained := range []bool{false, true} {
		s := newServePort("")
		var port otaPort = s
		var extra []string
		var signer []preparationConfig
		if chained {
			prep := preparedFake(0x54474732, "F4MLV-10")
			prep.chainRF = map[string]string{"RELAYY": "F4MLV-11"}
			prep.image = bytes.Repeat([]byte{0x5a}, 60000)
			prep.image[0] = 0xe9
			s.fakeOTA, s.running, s.name, s.address = prep.fakeOTA, prep.image, "F4MLV-11", "F4MLV-11"
			s.chained, s.canRelay, s.capable, s.watchBridge, s.watchRoute = true, true, true, true, true
			port = &chainPort{servePort: s, prep: prep}
			extra = []string{"--prepare-route", "--recipient", prep.rfTarget, "--relay-recipient", prep.rfRelay, "--chain", "F4MLV-11:RELAYY"}
			signer = []preparationConfig{{Signer: prep.sign}}
		}
		s.received, s.committed = append([]byte{}, s.image...), uint32(len(s.image))
		var out bytes.Buffer
		err := runNative(append(serveArgs(t, s), extra...), &out, func(string) (otaPort, error) { return port, nil }, s.clock, signer...)
		log := out.String()
		if err != nil || s.pending || !strings.Contains(log, "post_install_verified") {
			t.Fatal(chained, err, log)
		}
		if s.serveBody != nil || len(s.dataOffsets) != 0 || !strings.Contains(log, "image_already_stored") {
			t.Fatal("nothing was left to send", chained)
		}
	}
}
