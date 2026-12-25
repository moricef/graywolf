//go:build otabench

package radioota

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// TestBenchBridgeClose opens the bridge of the controller named by
// OTA_BENCH_CLOSE_PORT on the profile of OTA_BENCH_CLOSE_PROFILE ("frequency
// bandwidth sf cr power"), then closes it like a finished transfer. It sends
// no radio frame. Run it several times: the console speed changes each time.
func TestBenchBridgeClose(t *testing.T) {
	port, text := os.Getenv("OTA_BENCH_CLOSE_PORT"), os.Getenv("OTA_BENCH_CLOSE_PROFILE")
	if port == "" || text == "" {
		t.Skip("OTA_BENCH_CLOSE_PORT and OTA_BENCH_CLOSE_PROFILE are not set")
	}
	var log bytes.Buffer
	start := time.Now()
	emit := func(name string, fields map[string]any) {
		b, _ := json.Marshal(fields)
		log.WriteString(time.Since(start).Truncate(time.Millisecond).String() + " " + name + " " + string(b) + "\n")
	}
	br, err := openBridge(port, openOTAPort, wallClock{}, emit)
	if err != nil {
		t.Fatal(err, log.String())
	}
	e := &nativeEngine{bridge: br, clock: wallClock{}, event: emit}
	setup := br.command("PROFILEDEF 0 "+text, "PROFILEDEF 0 OK", 5*time.Second, time.Second)
	if setup == nil {
		setup = br.command("PROFILE 0", "PROFILE 0 OK", 5*time.Second, time.Second)
	}
	closing := time.Now()
	err = e.close()
	t.Logf("close took %v\n%s", time.Since(closing), log.String())
	if setup != nil || err != nil || !strings.Contains(log.String(), "controller_service_restored") {
		t.Fatal(setup, err)
	}
}
