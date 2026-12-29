//go:build otabench

package radioota

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// lossyPort hides a share of the page bitmap answers received over the air,
// as a direct link that loses frames at random does.
type lossyPort struct {
	otaPort
	key            []byte
	source, target string
	share          float64
	pending, ready bytes.Buffer
	answers, lost  int
}

func (p *lossyPort) Read(b []byte) (int, error) {
	if p.ready.Len() > 0 {
		return p.ready.Read(b)
	}
	n, err := p.otaPort.Read(b)
	if err != nil {
		return 0, err
	}
	p.pending.Write(b[:n])
	for {
		end := bytes.IndexByte(p.pending.Bytes(), '\n')
		if end < 0 {
			break
		}
		line := append([]byte{}, p.pending.Next(end+1)...)
		if raw, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(string(line)), "RX ")); err == nil {
			if r, err := decodeReply(p.key, p.source, p.target, raw); err == nil && r.Op == opWindowQuery {
				p.answers++
				if rand.Float64() < p.share {
					p.lost++
					continue
				}
			}
		}
		p.ready.Write(line)
	}
	if p.ready.Len() == 0 {
		return 0, nil
	}
	return p.ready.Read(b)
}

// TestBenchAnswerLoss sends a complete signed TTGO image over a direct link
// and hides OTA_BENCH_LOSS (0.11 by default) of the page bitmap answers.
func TestBenchAnswerLoss(t *testing.T) {
	dir, station, version := os.Getenv("OTA_BENCH_DIR"), os.Getenv("OTA_BENCH_STATION"), os.Getenv("OTA_BENCH_VERSION")
	share := .11
	if text := os.Getenv("OTA_BENCH_LOSS"); text != "" {
		var err error
		if share, err = strconv.ParseFloat(text, 64); err != nil {
			t.Fatal(err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	service := New(benchRoot, nil)
	cfg, err := service.Settings(station)
	must(err)
	image, err := os.ReadFile(os.Getenv("OTA_BENCH_IMAGE"))
	must(err)
	signing, ok, err := service.signingKey()
	if err != nil || !ok {
		t.Fatal("no signing key", err)
	}
	private, err := signing.private()
	must(err)
	manifest, err := SignManifest(Manifest{KeyID: signing.KeyID, Board: 0x54474732, Size: uint32(len(image)), SHA256: sha256.Sum256(image),
		Issued: uint32(time.Now().Unix()), Version: version}, private)
	must(err)
	// A stopped transfer resumes only with the manifest it started with.
	if earlier := os.Getenv("OTA_BENCH_MANIFEST"); earlier != "" {
		manifest, err = os.ReadFile(earlier)
		must(err)
	}
	store, err := configstore.Open(benchDB)
	must(err)
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	profiles, err := json.Marshal(map[string]Profile{"normal": cfg.Normal, "transfer": cfg.Transfer})
	must(err)
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		must(os.WriteFile(p, data, 0600))
		return p
	}
	signed := os.Getenv("OTA_BENCH_SIGNED")
	stationKey := credential(t, store, station, signed)
	args := []string{"--bridge", cfg.Bridge, "--source", benchSource, "--target", signed,
		"--key-file", write("target.key", []byte(base64.RawURLEncoding.EncodeToString(stationKey))),
		"--counter-file", filepath.Join(dir, "counter"), "--image", os.Getenv("OTA_BENCH_IMAGE"), "--log", filepath.Join(dir, "transfer.jsonl"),
		"--pause-file", filepath.Join(dir, "pause.request"), "--windowed", "--block-size", "128", "--negotiate-profile",
		"--radio-profiles", write("profiles.json", profiles), "--board-id", "0x54474732", "--expected-version", version,
		"--prepare-route", "--recipient", station, "--manifest", write("manifest.bin", manifest)}
	out, err := os.Create(filepath.Join(dir, "engine.out"))
	must(err)
	defer out.Close()
	port := &lossyPort{key: stationKey, source: benchSource, target: signed, share: share}
	started := time.Now()
	err = runNative(args, out, func(name string) (otaPort, error) {
		inner, err := openOTAPort(name)
		port.otaPort = inner
		return port, err
	}, wallClock{}, preparationConfig{Signer: func(rf, _, controller, command string) (string, uint64, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return commands.ReserveEnvelope(ctx, rf, controller, command)
	}})
	t.Logf("elapsed %s, %d of %d bitmap answers hidden", time.Since(started).Round(time.Second), port.lost, port.answers)
	must(err)
	log, err := os.ReadFile(filepath.Join(dir, "transfer.jsonl"))
	must(err)
	for _, event := range []string{"radio_confirmed", "post_install_verified", "controller_service_restored"} {
		if !strings.Contains(string(log), `"event":"`+event+`"`) {
			t.Error("missing event", event)
		}
	}
	t.Logf("link losses: %d", strings.Count(string(log), `"event":"link_lost"`))
}
