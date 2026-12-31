package radioota

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

type preparedPort struct {
	*fakeOTA
	roles                map[string]string
	rfTarget, rfRelay    string
	counters             map[string]uint64
	commands             []string
	fault                string
	statusReply          string
	unsupportedProfileRF string
	roleWrites           int
	armed                bool
	chainRF              map[string]string // further relays: RF name -> signed identity
	relayCommandKey      []byte
	paths                map[string]string // RF recipient -> APRS path of its last command
	lastActivity         time.Time
}

func preparedFake(board uint32, relay string) *preparedPort {
	p := newFakeOTA(board)
	p.relay = relay
	p.image = bytes.Repeat([]byte{0x61}, 8500)
	p.image[0] = 0xe9
	p.image[12] = 0
	p.image[13] = 0
	if board != 0x54474732 {
		p.image[12] = 9
	}
	copy(p.image[32:36], []byte{0x32, 0x54, 0xcd, 0xab})
	return &preparedPort{fakeOTA: p, roles: map[string]string{}, rfTarget: "GENATX", rfRelay: "RELAYX", counters: map[string]uint64{}}
}
func (p *preparedPort) sign(rf, signed, controller, cmd string) (string, uint64, error) {
	want := p.target
	if rf == p.rfRelay {
		want = p.relay
	}
	if call, ok := p.chainRF[rf]; ok {
		want = call
	}
	if signed != want || controller != p.source {
		return "", 0, errors.New("wrong signing identities")
	}
	p.counters[rf]++
	key := p.key
	if rf == p.rfRelay && p.relayCommandKey != nil {
		key = p.relayCommandKey
	}
	envelope, err := remoteactions.BuildRemoteCommandEnvelope(base64.RawURLEncoding.EncodeToString(key), controller, signed, p.counters[rf], cmd)
	return envelope, p.counters[rf], err
}
func (p *preparedPort) Write(b []byte) (int, error) {
	line := strings.TrimSpace(string(b))
	if !strings.HasPrefix(line, "TXRAW ") {
		if strings.HasPrefix(line, "TX ") {
			raw, err := hex.DecodeString(strings.TrimPrefix(line, "TX "))
			if err != nil {
				return 0, err
			}
			if p.relay != "" {
				raw = raw[13 : len(raw)-16]
			}
			if raw[4] == 6 {
				p.armed = true
			}
			p.lastActivity = p.clock.Now()
			if raw[4] == 5 || raw[4] == 19 {
				p.armed = false
			}
			if p.fault == "hmac" && raw[4] == 6 {
				p.rx.WriteString("TXDONE 0\n")
				return len(b), nil
			}
		}
		return p.fakeOTA.Write(b)
	}
	p.rx.WriteString("TXDONE 0\n")
	raw, err := hex.DecodeString(strings.TrimPrefix(line, "TXRAW "))
	if err != nil {
		return 0, err
	}
	if !bytes.HasPrefix(raw, []byte{0x3c, 0xff, 1}) {
		return 0, errors.New("wrong APRS frame")
	}
	packet := string(raw[3:])
	colon := strings.IndexByte(packet, ':')
	info := packet[colon+1:]
	rf := strings.TrimSpace(info[1:10])
	envelope := info[11:]
	parts := strings.Split(envelope, ":")
	if len(parts) != 5 {
		return 0, errors.New("invalid envelope")
	}
	counter, err := strconv.ParseUint(parts[2], 36, 64)
	if err != nil {
		return 0, err
	}
	command := parts[3]
	signed := p.target
	if rf == p.rfRelay {
		signed = p.relay
	}
	if call, ok := p.chainRF[rf]; ok {
		signed = call
	}
	if p.paths != nil {
		p.paths[rf] = packet[:colon]
	}
	key := p.key
	if rf == p.rfRelay && p.relayCommandKey != nil {
		key = p.relayCommandKey
	}
	expected, err := remoteactions.BuildRemoteCommandEnvelope(base64.RawURLEncoding.EncodeToString(key), p.source, signed, counter, command)
	if err != nil || expected != envelope {
		return 0, errors.New("bad APRS signature")
	}
	if rf == p.rfTarget && p.relay != "" && !strings.Contains(packet[:colon], ","+p.rfRelay+",") {
		return 0, errors.New("target APRS command omitted RF relay identity")
	}
	p.commands = append(p.commands, rf+":"+command)
	if p.clock.Now().Sub(p.lastActivity) > 60*time.Second {
		p.armed = false
	}
	answer := ""
	if p.fault == "ack-only" {
		answer = "ackAB"
	} else if p.fault == "reject" {
		answer = "AUTH FAILED"
	} else {
		switch {
		case strings.HasPrefix(command, "OTA=PROFILE,"):
			answer = "OTA PROFILE READY (RAM)"
			if p.fault == "unsupported-profile" || p.unsupportedProfileRF == rf {
				answer = "OTA UNSUPPORTED PROFILE"
			}
		case command == "OTA=?":
			armed := 0
			if p.armed && rf == p.rfTarget {
				armed = 1
			}
			answer = fmt.Sprintf("OTA NORMAL ARMED=%d PROFILE=0", armed)
			if p.statusReply != "" {
				answer = p.statusReply
			}
		case command == "OTA=ROUTE?":
			answer = p.roles[rf]
			if answer == "" {
				answer = "OTA ROUTE OFF KEY=1"
			}
		case strings.HasPrefix(command, "OTA=RELAY,"):
			p.roleWrites++
			answer = fmt.Sprintf("OTA ROUTE RELAY %s>%s KEY=1", p.source, p.target)
			if parts := strings.Split(strings.TrimPrefix(command, "OTA=RELAY,"), ","); len(parts) == 3 {
				answer = fmt.Sprintf("OTA ROUTE RELAY %s>%s FROM %s TO %s KEY=1", p.source, parts[0], parts[1], parts[2])
			}
			p.roles[rf] = answer
		case strings.HasPrefix(command, "OTA=VIA,"):
			p.roleWrites++
			answer = fmt.Sprintf("OTA ROUTE TARGET VIA %s FROM %s KEY=1", strings.TrimPrefix(command, "OTA=VIA,"), p.source)
			p.roles[rf] = answer
		case command == "OTA=ROUTE,OFF":
			p.roleWrites++
			p.roles[rf] = "OTA ROUTE OFF KEY=1"
			answer = p.roles[rf]
		default:
			return 0, fmt.Errorf("unexpected preparation command %s", command)
		}
	}
	// Stale/wrong source and APRS ACK must not satisfy a command.
	bad := fmt.Sprintf("OTHER>APRS::%-9s:OTA NORMAL ARMED=0 PROFILE=0", p.source)
	fmt.Fprintf(&p.rx, "RX %x\n", append([]byte{0x3c, 0xff, 1}, bad...))
	// Field case (N7UV, OATMAN via FLGSTF): the relayed copy of the target's
	// previous route answer arrives after the profile command was sent.
	if p.fault == "late-route-copy" && strings.HasPrefix(command, "OTA=PROFILE,") && p.roles[rf] != "" {
		late := fmt.Sprintf("%s>APLRG1,%s*,RFONLY::%-9s:%s", rf, p.rfRelay, p.source, p.roles[rf])
		fmt.Fprintf(&p.rx, "RX %x\n", append([]byte{0x3c, 0xff, 1}, late...))
	}
	reply := fmt.Sprintf("%s>APLRG1::%-9s:%s", rf, p.source, answer)
	fmt.Fprintf(&p.rx, "RX %x\n", append([]byte{0x3c, 0xff, 1}, reply...))
	return len(b), nil
}
func (p *preparedPort) args(t *testing.T, preflight bool) []string {
	args := nativeArgs(t, p.fakeOTA)
	args = append(args, "--prepare-route", "--recipient", p.rfTarget, "--relay-recipient", p.rfRelay)
	if preflight {
		args = append(args, "--preflight-only")
	}
	return args
}
func TestPreparationProbePreservesCandidateAndRequiresHMAC(t *testing.T) {
	for _, relay := range []string{"", "F4MLV-10"} {
		t.Run(relay, func(t *testing.T) {
			p := preparedFake(0x51524c50, relay)
			p.committed = 4096
			p.received = make([]byte, len(p.image))
			copy(p.received, p.image[:4096])
			var out bytes.Buffer
			if err := runNative(p.args(t, true), &out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign}); err != nil {
				t.Fatal(err, out.String())
			}
			if p.committed != 4096 || len(p.dataOffsets) != 0 || p.manifestCount != 0 {
				t.Fatal("preflight changed candidate")
			}
			for _, op := range p.ops {
				if op == 5 || op == 11 || (op >= 15 && op != opDepotStatus) { // DEPOT_STATUS only reads
					t.Fatal("preflight sent a destructive/transfer operation", op)
				}
			}
			for _, event := range []string{"route_authenticated", "preflight_session_released", "preflight_verified", "controller_service_restored"} {
				if !strings.Contains(out.String(), event) {
					t.Fatal(event, out.String())
				}
			}
			if relay != "" && p.roleWrites != 2 {
				t.Fatal("route roles were not prepared", p.commands)
			}
		})
	}
	p := preparedFake(0x54474732, "F4MLV-10")
	p.fault = "hmac"
	var out bytes.Buffer
	if err := runNative(p.args(t, true), &out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign}); err == nil {
		t.Fatal("probe accepted no HMAC reply")
	}
	if strings.Contains(out.String(), "preflight_verified") || len(p.dataOffsets) != 0 {
		t.Fatal(out.String())
	}
}
func TestSharedStationIdentityViaTacticalRelay(t *testing.T) {
	p := preparedFake(0x51524c50, "FLGSTF")
	p.source, p.target = "N7UV-13", "N7UV"
	p.rfRelay, p.rfTarget = "FLGSTF", "TLGRPH"
	p.chainRF = map[string]string{"FLGSTF": "N7UV"}
	p.relayCommandKey = bytes.Repeat([]byte{0x74}, 32)
	var out bytes.Buffer
	if err := runNative(p.args(t, false), &out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign, SharedRelayRF: "FLGSTF"}); err != nil {
		t.Fatal(err, out.String())
	}
	if p.roles["TLGRPH"] != "OTA ROUTE TARGET VIA FLGSTF FROM N7UV-13 KEY=1" || p.roleWrites != 2 || len(p.dataOffsets) == 0 {
		t.Fatal("shared-identity transfer did not use tactical relay", p.roles)
	}
}

func TestPreparationRejectsAckAndAuthenticationFailure(t *testing.T) {
	for _, fault := range []string{"ack-only", "reject"} {
		p := preparedFake(0x54474732, "F4MLV-10")
		p.fault = fault
		var out bytes.Buffer
		if err := runNative(p.args(t, true), &out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign}); err == nil {
			t.Fatal(fault)
		}
		if len(p.ops) != 0 || p.roleWrites != 0 || !p.closed {
			t.Fatal("rejection did not stop before binary traffic")
		}
	}
}
func TestPreparationExplainsPreviousSessionState(t *testing.T) {
	for _, tc := range []struct{ reply, want string }{
		{"OTA FAST ARMED=0 PROFILE=1", "temporary transfer radio profile"},
		{"OTA NORMAL ARMED=1 PROFILE=0", "previous radio update session open"},
	} {
		t.Run(tc.reply, func(t *testing.T) {
			p := preparedFake(0x54474732, "")
			p.statusReply = tc.reply
			p.committed = 4096
			var out bytes.Buffer
			err := runNative(p.args(t, true), &out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "65 seconds") || !strings.Contains(err.Error(), tc.reply) {
				t.Fatalf("unexpected diagnostic: %v", err)
			}
			if p.committed != 4096 || len(p.ops) != 0 || p.roleWrites != 0 {
				t.Fatal("state refusal modified the saved candidate or roles")
			}
		})
	}
}

func TestPreparationBeforeWholeTransfer(t *testing.T) {
	p := preparedFake(0x51524c50, "F4MLV-10")
	var out bytes.Buffer
	if err := runNative(p.args(t, false), &out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign}); err != nil {
		t.Fatal(err, out.String())
	}
	if !bytes.Equal(p.received, p.image) || p.roleWrites != 2 || !strings.Contains(out.String(), "post_install_verified") {
		t.Fatal(out.String())
	}
	if strings.Index(out.String(), "route_authenticated") > strings.Index(out.String(), "page_committed") {
		t.Fatal("firmware sent before route proof")
	}
}
func TestPreparationServiceReadySurvivesRestart(t *testing.T) {
	p := preparedFake(0x54474732, "F4MLV-10")
	root := t.TempDir()
	var svc *Service
	svc = New(root, func(args []string, out io.Writer) error {
		return runNative(args, out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign})
	})
	cfg := settings()
	cfg.Via = p.relay
	cfg.RelayRecipient = p.rfRelay
	cfg.RouteSecret = base64.RawURLEncoding.EncodeToString(p.routeKey)
	if err := svc.Save(p.rfTarget, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Start(p.rfTarget, p.source, p.target, base64.RawURLEncoding.EncodeToString(p.key), p.image, Options{ExpectedVersion: "new", PrepareRoute: true, PreflightOnly: true}); err != nil {
		t.Fatal(err)
	}
	j := wait(t, svc, p.rfTarget)
	if j.State != "ready" || !j.RouteAuthenticated || !j.SessionReleased || !j.PreflightVerified || j.PostInstallVerified {
		t.Fatal(j)
	}
	restored := New(root, nil).Status(p.rfTarget)
	if restored.State != "ready" {
		t.Fatal(restored)
	}
	if _, err := os.Stat(filepath.Join(root, "transfers", j.ID, "target.key")); !os.IsNotExist(err) {
		t.Fatal("temporary key retained")
	}
}

// Two relays: the first is configured towards the second, the second towards
// the target, each command travels through the relays before it, and the
// target is told to expect the second relay.
func TestPreparationThroughRelayChain(t *testing.T) {
	p := preparedFake(0x54474732, "F4MLV-10")
	p.chainRF = map[string]string{"RELAYY": "F4MLV-11"}
	p.paths = map[string]string{}
	args := append(p.args(t, true), "--chain", "F4MLV-11:RELAYY")
	var log bytes.Buffer
	err := runNative(args, &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	want := map[string]string{
		"RELAYX": fmt.Sprintf("OTA ROUTE RELAY %s>%s FROM %s TO F4MLV-11 KEY=1", p.source, p.target, p.source),
		"RELAYY": fmt.Sprintf("OTA ROUTE RELAY %s>%s FROM F4MLV-10 TO %s KEY=1", p.source, p.target, p.target),
		"GENATX": fmt.Sprintf("OTA ROUTE TARGET VIA F4MLV-11 FROM %s KEY=1", p.source),
	}
	for rf, role := range want {
		if p.roles[rf] != role {
			t.Fatalf("%s role %q, want %q", rf, p.roles[rf], role)
		}
	}
	paths := map[string]string{
		"RELAYX": p.source + ">APGRWO,RFONLY",
		"RELAYY": p.source + ">APGRWO,RELAYX,RFONLY",
		"GENATX": p.source + ">APGRWO,RELAYX,RELAYY,RFONLY",
	}
	for rf, path := range paths {
		if p.paths[rf] != path {
			t.Fatalf("%s reached by %q, want %q", rf, p.paths[rf], path)
		}
	}
	first := strings.Index(strings.Join(p.commands, " "), "RELAYY:")
	if first < 0 || strings.Index(strings.Join(p.commands, " "), "RELAYX:OTA=RELAY,") > first {
		t.Fatalf("second relay checked before the first was configured: %v", p.commands)
	}
}

// A complete update through two relays: the controller still talks only to
// the first relay, so the transfer itself is unchanged apart from its delays.
func TestUpdateThroughRelayChain(t *testing.T) {
	p := preparedFake(0x54474732, "F4MLV-10")
	p.chainRF = map[string]string{"RELAYY": "F4MLV-11"}
	args := append(p.args(t, false), "--chain", "F4MLV-11:RELAYY")
	var log bytes.Buffer
	err := runNative(args, &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	for _, event := range []string{`"relays":["F4MLV-10","F4MLV-11"]`, "post_install_verified", "controller_service_restored"} {
		if !strings.Contains(log.String(), event) {
			t.Fatalf("missing %s", event)
		}
	}
}

func TestRelayChainArguments(t *testing.T) {
	for _, bad := range []string{"F4MLV-10", "F4MLV-11,F4MLV-11", "f4mlv-11", "F4MLV-11:", "A,B,C,D", "F4MLV-2"} {
		if _, err := parseChain(bad, "F4MLV-2", "F4MLV-15", "F4MLV-10"); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	chain, err := parseChain("F4MLV-11:RELAYY, F4MLV-12", "F4MLV-2", "F4MLV-15", "F4MLV-10")
	if err != nil || len(chain) != 2 || chain[0] != (hop{"F4MLV-11", "RELAYY"}) || chain[1] != (hop{"F4MLV-12", "F4MLV-12"}) {
		t.Fatalf("%v %v", chain, err)
	}
	s := settings()
	s.Via = "F4MLV-10"
	s.RouteSecret = secret
	s.Chain = []Hop{{Callsign: "F4MLV-11", Recipient: "RELAYY"}}
	if err := s.Validate(); err != nil || s.chainArg() != "F4MLV-11:RELAYY" {
		t.Fatalf("%v %q", err, s.chainArg())
	}
	other := s.Normal
	other.Frequency = 434100000
	s.TargetNormal = &other
	if s.Validate() == nil {
		t.Fatal("chain accepted with a rendezvous")
	}
	s.TargetNormal, s.Via = nil, ""
	if s.Validate() == nil {
		t.Fatal("chain accepted without a first relay")
	}
}

// The answer to ABORT is lost each time: before the transfer, after the
// confirmation and after the final readback. The update still succeeds.
func TestUpdateSurvivesLostSessionEnd(t *testing.T) {
	p := preparedFake(0x54474732, "F4MLV-10")
	p.chainRF = map[string]string{"RELAYY": "F4MLV-11"}
	p.loseAbortReply = true
	args := append(p.args(t, false), "--chain", "F4MLV-11:RELAYY", "--replace-existing")
	var log bytes.Buffer
	err := runNative(args, &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if n := strings.Count(log.String(), "session_end_unconfirmed"); n != 3 {
		t.Fatalf("%d unconfirmed session ends, want 3", n)
	}
	if !strings.Contains(log.String(), "post_install_verified") {
		t.Fatal("installation not verified")
	}
}

// One block without TXDONE is repaired within its page; two in a row still
// count as a lost link.
func TestMissingBlockConfirmation(t *testing.T) {
	for _, tc := range []struct {
		lost  []uint32
		event string
		never string
	}{
		{[]uint32{256}, "repair_page", "link_lost"},
		{[]uint32{256, 384}, "link_recovered", "repair_page"},
	} {
		p := preparedFake(0x54474732, "F4MLV-10")
		p.loseBlocks = map[uint32]bool{}
		for _, offset := range tc.lost {
			p.loseBlocks[offset] = true
		}
		var log bytes.Buffer
		err := runNative(p.args(t, false), &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign})
		if err != nil {
			t.Fatalf("%v: %v\n%s", tc.lost, err, log.String())
		}
		if out := log.String(); !strings.Contains(out, `"event":"`+tc.event+`"`) || strings.Contains(out, `"event":"`+tc.never+`"`) || !strings.Contains(out, "post_install_verified") {
			t.Fatalf("lost %v: want %s without %s", tc.lost, tc.event, tc.never)
		}
	}
}

// Answers to HELLO lost after the restart: the candidate is still confirmed
// before the station's 180-second rollback.
func TestCandidateConfirmedAfterLostHellos(t *testing.T) {
	for lost := 0; lost <= 2; lost++ {
		p := preparedFake(0x54474732, "F4MLV-10")
		p.chainRF = map[string]string{"RELAYY": "F4MLV-11"}
		p.loseBootHellos, p.expireSessions = lost, true
		if lost < 2 { // the answer to the activation is lost as well
			p.fakeOTA.fault = "activate-timeout"
		}
		args := append(p.args(t, false), "--chain", "F4MLV-11:RELAYY")
		var log bytes.Buffer
		if err := runNative(args, &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign}); err != nil {
			t.Fatalf("%d lost: %v\n%s", lost, err, log.String())
		}
		at := map[string]float64{}
		for _, line := range strings.Split(log.String(), "\n") {
			var e struct {
				Event string  `json:"event"`
				Time  float64 `json:"time"`
			}
			if json.Unmarshal([]byte(line), &e) == nil {
				at[e.Event] = e.Time
			}
		}
		if d := at["radio_confirmed"] - at["activation_starting"]; at["radio_confirmed"] == 0 || d > 180 {
			t.Fatalf("%d lost: confirmed after %.0f s", lost, d)
		}
	}
}

// A station keeps its relay role in flash. When the route of a target changes,
// the relays it no longer uses are switched off, each through the path that
// configured it, and never when they have been given another role since.
func TestRouteChangeClearsUnusedRelays(t *testing.T) {
	roles := openRelayRoles(t.TempDir(), nil)
	prepare := func(p *preparedPort, extra ...string) string {
		t.Helper()
		p.closed = false
		p.lastActivity = p.clock.Now().Add(-time.Hour)
		var log bytes.Buffer
		err := runNative(append(p.args(t, true), extra...), &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign, roles: roles})
		if err != nil {
			t.Fatalf("%v\n%s", err, log.String())
		}
		return log.String()
	}
	station := func(relay, rf string, others map[string]string, held map[string]string) *preparedPort {
		p := preparedFake(0x54474732, relay)
		p.rfRelay, p.chainRF, p.paths = rf, others, map[string]string{}
		for name, role := range held {
			p.roles[name] = role
		}
		return p
	}
	recorded := func(p *preparedPort) (names []string) {
		t.Helper()
		all, err := roles.unused(p.source, p.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range all {
			names = append(names, r.Recipient)
		}
		return
	}

	// Two relays, then only the second one.
	first := station("F4MLV-10", "RELAYX", map[string]string{"RELAYY": "F4MLV-11"}, nil)
	prepare(first, "--chain", "F4MLV-11:RELAYY")
	if got := recorded(first); len(got) != 2 {
		t.Fatalf("recorded %v", got)
	}
	second := station("F4MLV-11", "RELAYY", map[string]string{"RELAYX": "F4MLV-10"}, first.roles)
	log := prepare(second)
	if second.roles["RELAYX"] != "OTA ROUTE OFF KEY=1" || !strings.Contains(log, `"event":"unused_relay_cleared"`) {
		t.Fatalf("%v\n%s", second.roles, log)
	}
	if want := fmt.Sprintf("OTA ROUTE RELAY %s>%s KEY=1", second.source, second.target); second.roles["RELAYY"] != want {
		t.Fatalf("relay in use holds %q", second.roles["RELAYY"])
	}
	if got := recorded(second); len(got) != 1 || got[0] != "RELAYY" {
		t.Fatalf("recorded %v", got)
	}

	// Same route again: nothing to clear.
	second.commands = nil
	prepare(second)
	if strings.Contains(strings.Join(second.commands, " "), "RELAYX:") {
		t.Fatalf("cleared relay asked again: %v", second.commands)
	}

	// The relay serves another target since: it is left alone and forgotten.
	other := "OTA ROUTE RELAY F4MLV-2>OTHER KEY=1"
	third := station("F4MLV-10", "RELAYX", map[string]string{"RELAYY": "F4MLV-11"}, map[string]string{"RELAYY": other})
	prepare(third)
	if third.roles["RELAYY"] != other || strings.Contains(strings.Join(third.commands, " "), "RELAYY:OTA=ROUTE,OFF") {
		t.Fatalf("role of another route changed: %v", third.commands)
	}
	if got := recorded(third); len(got) != 1 || got[0] != "RELAYX" {
		t.Fatalf("recorded %v", got)
	}
}

// The second relay of an earlier chain is reached through the first one.
func TestUnusedRelayKeepsItsPath(t *testing.T) {
	roles := openRelayRoles(t.TempDir(), nil)
	p := preparedFake(0x54474732, "F4MLV-10")
	p.chainRF, p.paths = map[string]string{"RELAYY": "F4MLV-11"}, map[string]string{}
	run := func(args []string) string {
		t.Helper()
		p.closed = false
		var log bytes.Buffer
		if err := runNative(args, &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign, roles: roles}); err != nil {
			t.Fatalf("%v\n%s", err, log.String())
		}
		return log.String()
	}
	run(append(p.args(t, true), "--chain", "F4MLV-11:RELAYY"))
	run(p.args(t, true))
	if p.roles["RELAYY"] != "OTA ROUTE OFF KEY=1" || p.paths["RELAYY"] != p.source+">APGRWO,RELAYX,RFONLY" {
		t.Fatalf("%q by %q", p.roles["RELAYY"], p.paths["RELAYY"])
	}
}

// An unused relay that cannot be switched off (here, its control key is gone)
// does not stop the update.
// It stays on the list for the next preparation.
func TestUnusedRelayNotClearedIsReported(t *testing.T) {
	root := t.TempDir()
	job := &Job{Source: "F4MLV-2", SignedTarget: "F4MLV-15", Relay: "F4MLV-12", RelayRecipient: "GONE", Options: Options{PrepareRoute: true}}
	roles := openRelayRoles(root, map[string]*Job{"GENATX": job})
	p := preparedFake(0x54474732, "F4MLV-10")
	job.Source, job.SignedTarget = p.source, p.target
	if err := os.Remove(roles.path); err != nil {
		t.Fatal(err)
	}
	roles = openRelayRoles(root, map[string]*Job{"GENATX": job}) // no control key for GONE
	var log bytes.Buffer
	err := runNative(p.args(t, true), &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign, roles: roles})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if !strings.Contains(log.String(), `"event":"unused_relay_kept"`) || !strings.Contains(log.String(), "preflight_verified") {
		t.Fatal(log.String())
	}
	left, err := openRelayRoles(root, nil).unused(p.source, p.target, []hop{{"F4MLV-10", "RELAYX"}})
	if err != nil || len(left) != 1 || left[0].Recipient != "GONE" || left[0].Signed != "F4MLV-12" {
		t.Fatalf("%+v %v", left, err)
	}
}
