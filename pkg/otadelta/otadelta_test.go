package otadelta

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestSuffixArray(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for n := range 400 {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte(r.Intn(1 + n%5))
		}
		want := make([]int32, n+1)
		for i := range want {
			want[i] = int32(i)
		}
		slices.SortFunc(want, func(a, b int32) int { return bytes.Compare(data[a:], data[b:]) })
		if got := suffixArray(data); !slices.Equal(got, want) {
			t.Fatalf("n=%d: %v, want %v", n, got, want)
		}
	}
}

func roundTrip(t *testing.T, from, to []byte) []byte {
	t.Helper()
	patch, err := Create(from, to)
	if err != nil {
		t.Fatal(err)
	}
	container, err := Pack(patch)
	if err != nil {
		t.Fatal(err)
	}
	unpacked, err := Unpack(container)
	if err != nil || !bytes.Equal(unpacked, patch) {
		t.Fatalf("container round trip: %v", err)
	}
	if got, err := Apply(from, unpacked); err != nil || !bytes.Equal(got, to) {
		t.Fatalf("patch round trip: %v", err)
	}
	return patch
}

// The vectors come from detools itself (testdata/make_vectors.py).
func TestPatchesMatchDetools(t *testing.T) {
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Name, From, To, Patch string }
	if err = json.Unmarshal(raw, &vectors); err != nil || len(vectors) == 0 {
		t.Fatal("vectors", err)
	}
	for _, v := range vectors {
		from, _ := hex.DecodeString(v.From)
		to, _ := hex.DecodeString(v.To)
		if got := hex.EncodeToString(roundTrip(t, from, to)); got != v.Patch {
			t.Errorf("%s: patch differs from detools", v.Name)
		}
	}
}

func TestAlteredPatchesStayBounded(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	from := make([]byte, 6000)
	r.Read(from)
	to := append(append(bytes.Clone(from[3000:]), 1, 2, 3), from[:2500]...)
	patch := roundTrip(t, from, to)
	for n := range patch {
		if _, err := Apply(from, patch[:n]); err == nil {
			t.Fatalf("accepted a patch truncated to %d bytes", n)
		}
	}
	container, _ := Pack(patch)
	for range 20000 {
		p := bytes.Clone(patch)
		p[r.Intn(len(p))] ^= byte(1 + r.Intn(255))
		if got, err := Apply(from, p); err == nil && len(got) > MaxImage {
			t.Fatal("unbounded output")
		}
		c := bytes.Clone(container)
		c[r.Intn(len(c))] ^= byte(1 + r.Intn(255))
		_, _ = Unpack(c)
	}
	if _, err := Create(nil, to); err == nil {
		t.Fatal("empty base accepted")
	}
	if _, err := Create(from, nil); err == nil {
		t.Fatal("empty image accepted")
	}
}

// OTA_DELTA_FROM and OTA_DELTA_TO name two firmware files. With OTA_DETOOLS
// naming a detools executable, its patch must be identical. OTA_DELTA_OUT
// keeps the packed patch, for the firmware's decoder test.
func TestFirmwarePair(t *testing.T) {
	a, b := os.Getenv("OTA_DELTA_FROM"), os.Getenv("OTA_DELTA_TO")
	if a == "" || b == "" {
		t.Skip("OTA_DELTA_FROM and OTA_DELTA_TO not set")
	}
	from, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	to, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	patch := roundTrip(t, from, to)
	container, _ := Pack(patch)
	t.Logf("image %d, patch %d, container %d", len(to), len(patch), len(container))
	if out := os.Getenv("OTA_DELTA_OUT"); out != "" {
		if err := os.WriteFile(out, container, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if tool := os.Getenv("OTA_DETOOLS"); tool != "" {
		out := filepath.Join(t.TempDir(), "patch")
		if msg, err := exec.Command(tool, "create_patch", "-c", "none", a, b, out).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, msg)
		}
		if want, err := os.ReadFile(out); err != nil || !bytes.Equal(want, patch) {
			t.Fatalf("patch differs from detools: %v", err)
		}
	}
}
