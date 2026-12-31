package radioota

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
)

const (
	opAbort          byte = 5
	opHello          byte = 6
	opConfirm        byte = 7
	opStatus         byte = 8
	opReactivate     byte = 10
	opPrepare        byte = 11
	opReturn         byte = 12
	opNetwork        byte = 14
	opWindowStart    byte = 15
	opWindowData     byte = 16
	opWindowQuery    byte = 17
	opWindowFinish   byte = 18
	opWindowActivate byte = 19
	opRadioState     byte = 32
	opRendezvous     byte = 33
	opMaintain       byte = 34
	opRelease        byte = 35
	opServeSource    byte = 36
	opServe          byte = 37
	opServeStatus    byte = 38
	opServeStop      byte = 39
	opRestart        byte = 40
	opDepotSelect    byte = 41
	opDepotStatus    byte = 42
	opDeltaStatus    byte = 44
	opDeltaApply     byte = 45
	opGroupJoin      byte = 46
	opGroupData      byte = 47
	opGroupParity    byte = 48
)

var otaPrefix = []byte{0x3c, 0xff, 0x7e, 2}
var routePrefix = []byte{0x3c, 0xff, 0x7d, 1}

func tag(key []byte, domain string, raw []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(domain))
	m.Write(raw)
	return m.Sum(nil)[:16]
}
func identity(s string) []byte { b := make([]byte, 8); copy(b, s); return b }
func frame(key []byte, source, target string, nonce [8]byte, op byte, offset uint32, payload []byte) ([]byte, error) {
	if len(key) != 32 || !address.MatchString(source) || !address.MatchString(target) || len(payload) > 204 {
		return nil, errors.New("invalid OTA frame parameters")
	}
	b := make([]byte, 35+len(payload))
	copy(b, otaPrefix)
	b[4] = op
	copy(b[5:13], nonce[:])
	binary.BigEndian.PutUint32(b[13:17], offset)
	binary.BigEndian.PutUint16(b[17:19], uint16(len(payload)))
	copy(b[19:27], identity(source))
	copy(b[27:35], identity(target))
	copy(b[35:], payload)
	return append(b, tag(key, "LORA-APRS-OTA2", b)...), nil
}

type radioReply struct {
	Nonce                      [8]byte
	Op                         byte
	Status                     byte
	Offset, Written            uint32
	Bitmap                     uint32
	HasBitmap                  bool
	Proof                      *BootProof
	WiFiMode                   byte
	Connected, ActiveInterface bool
	HasNetwork                 bool
	Radio                      *radioState
	Serve                      *serveState
	Depot                      *DepotInventory
	// Room for a patch in bytes (DELTA_STATUS), 0 when the board has none.
	HasPatchRoom bool
	PatchRoom    uint32
	// Reconstruction from the patch (DELTA_APPLY): state, image bytes written.
	HasApply   bool
	ApplyState byte
	ApplyBytes uint32
}

// DepotInventory is a station's image depot (DEPOT_STATUS). Available is
// false on boards without the 8 MB flash the depot needs.
type DepotInventory struct {
	Available bool        `json:"available"`
	Slots     []DepotSlot `json:"slots"`
}

// DepotSlot describes one depot slot. Only a complete slot can be served.
type DepotSlot struct {
	Complete bool   `json:"complete"`
	Size     uint32 `json:"size,omitempty"`
	Board    string `json:"board,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	// Compressed is the size of the compressed container the slot holds, 0 for
	// a plain image. Size and SHA256 always describe the image itself.
	Compressed uint32 `json:"compressed_size,omitempty"`
}

const (
	depotSlotBytes = 41
	// DEPOT_STATUS offset asking for the container sizes too. Earlier firmware
	// ignores it and answers with the slots alone.
	depotContainers uint32 = 1
)

func boardName(id uint32) string {
	switch id {
	case 0x54474732:
		return "TTGO LoRa32 V2.1"
	case 0x484C5633:
		return "Heltec V3"
	case 0x51524C50:
		return "QRP Labs LightGateway Plus"
	case 0x54423157:
		return "LilyGO T-Beam 1W"
	}
	return fmt.Sprintf("unknown board 0x%08x", id)
}

// serveState is a serving station's progress (SERVE_STATUS).
type serveState struct {
	State, Failure           byte
	Position, Total, Repairs uint32
}

const (
	serveDone   = 5
	serveFailed = 6
)

// States of DELTA_APPLY.
const (
	applyRunning = 1
	applyDone    = 2
	applyFailed  = 3
)

func decodeReply(key []byte, source, target string, b []byte) (radioReply, error) {
	var r radioReply
	if len(b) < 57 || !bytes.Equal(b[:4], otaPrefix) || b[4] != 128 || len(b) != 51+int(binary.BigEndian.Uint16(b[17:19])) || !bytes.Equal(b[19:27], identity(target)) || !bytes.Equal(b[27:35], identity(source)) || !hmac.Equal(b[len(b)-16:], tag(key, "LORA-APRS-OTA2", b[:len(b)-16])) {
		return r, errors.New("invalid authenticated OTA reply")
	}
	copy(r.Nonce[:], b[5:13])
	r.Offset = binary.BigEndian.Uint32(b[13:17])
	p := b[35 : len(b)-16]
	r.Op = p[0]
	r.Status = p[1]
	r.Written = binary.BigEndian.Uint32(p[2:6])
	switch r.Op {
	case opRadioState, opRendezvous, opMaintain, opRelease:
		if len(p) != 37 || p[6] != 1 || p[7] > 3 || p[8] > 1 || p[9] > 1 || p[10] > 1 {
			return r, errors.New("unsupported radio coordination proof")
		}
		r.Radio = &radioState{Phase: p[7], Armed: p[8] != 0, RouteBusy: p[9] != 0, Known: p[10] != 0, Service: decodeProfile(p[11:22]), Applied: decodeProfile(p[22:33]), Sequence: binary.BigEndian.Uint32(p[33:37])}
	case opWindowStart, opWindowQuery:
		if len(p) != 10 {
			return r, errors.New("unexpected bitmap width for 128-byte blocks")
		}
		r.HasBitmap = true
		r.Bitmap = binary.BigEndian.Uint32(p[6:10])
	case opServeStatus:
		if len(p) != 20 || p[6] > serveFailed {
			return r, errors.New("invalid serving status")
		}
		r.Serve = &serveState{State: p[6], Failure: p[7], Position: binary.BigEndian.Uint32(p[8:12]), Total: binary.BigEndian.Uint32(p[12:16]), Repairs: binary.BigEndian.Uint32(p[16:20])}
	case opDepotStatus:
		if r.Status != 0 {
			return r, nil // firmware without an image depot refuses it
		}
		const slots = 7 + 2*depotSlotBytes
		if len(p) != slots && len(p) != slots+8 || p[6] > 1 {
			return r, errors.New("invalid image depot status")
		}
		inv := &DepotInventory{Available: p[6] == 1}
		for i := 0; i < 2; i++ {
			s := p[7+i*depotSlotBytes : 7+(i+1)*depotSlotBytes]
			slot := DepotSlot{Complete: s[0] == 1}
			if slot.Complete {
				slot.Size = binary.BigEndian.Uint32(s[1:5])
				slot.Board = boardName(binary.BigEndian.Uint32(s[5:9]))
				slot.SHA256 = hex.EncodeToString(s[9:41])
				if len(p) > slots {
					slot.Compressed = binary.BigEndian.Uint32(p[slots+4*i:])
				}
			}
			inv.Slots = append(inv.Slots, slot)
		}
		r.Depot = inv
	case opDeltaApply:
		if r.Status != 0 {
			return r, nil
		}
		if len(p) != 11 || p[6] > applyFailed {
			return r, errors.New("invalid patch progress")
		}
		r.HasApply, r.ApplyState, r.ApplyBytes = true, p[6], binary.BigEndian.Uint32(p[7:11])
	case opDeltaStatus:
		if r.Status != 0 {
			return r, nil // older firmware refuses it with its boot status
		}
		if len(p) != 11 || p[6] != 1 {
			return r, errors.New("unsupported delta status")
		}
		r.HasPatchRoom = true
		r.PatchRoom = binary.BigEndian.Uint32(p[7:11])
	case opNetwork:
		if len(p) != 9 || p[6] > 3 || p[7] > 1 || p[8] > 1 {
			return r, errors.New("invalid network status")
		}
		r.HasNetwork = true
		r.WiFiMode = p[6]
		r.Connected = p[7] != 0
		r.ActiveInterface = p[8] != 0
	default:
		if len(p) == 6 {
			return r, nil
		}
		if len(p) < 48 || p[6] > 1 {
			return r, errors.New("invalid boot status")
		}
		n := int(p[15])
		if n > 40 || len(p) != 48+n {
			return r, errors.New("invalid firmware version size")
		}
		for _, v := range p[16 : 16+n] {
			if v < 32 || v > 126 {
				return r, errors.New("invalid firmware version")
			}
		}
		pending := p[6] == 1
		r.Proof = &BootProof{Pending: &pending, Running: binary.BigEndian.Uint32(p[7:11]), Boot: binary.BigEndian.Uint32(p[11:15]), Version: string(p[16 : 16+n]), ImageSHA: hex.EncodeToString(p[16+n:])}
	}
	return r, nil
}
func wrapRoute(key []byte, source string, inner []byte) ([]byte, error) {
	if len(key) != 32 || len(inner) < 51 || len(inner) > 226 {
		return nil, errors.New("invalid route frame")
	}
	b := append(append(append([]byte{}, routePrefix...), 0), identity(source)...)
	b = append(b, inner...)
	return append(b, tag(key, "LORA-APRS-OTA-HOP1", b)...), nil
}
func unwrapRoute(key []byte, relay string, b []byte) ([]byte, error) {
	if len(b) < 80 || len(b) > 255 || !bytes.Equal(b[:4], routePrefix) || b[4] != 3 || !bytes.Equal(b[5:13], identity(relay)) || !hmac.Equal(b[len(b)-16:], tag(key, "LORA-APRS-OTA-HOP1", b[:len(b)-16])) {
		return nil, errors.New("invalid authenticated route reply")
	}
	inner := b[13 : len(b)-16]
	if len(inner) < 51 || !bytes.Equal(inner[:4], otaPrefix) || len(inner) != 51+int(binary.BigEndian.Uint16(inner[17:19])) {
		return nil, errors.New("invalid routed payload")
	}
	return inner, nil
}

type protocolError struct {
	Op, Status byte
	Written    uint32
	Offset     uint32
}

func (e *protocolError) Error() string {
	if text := manifestStatusText(e.Status); text != "" {
		return fmt.Sprintf("OTA operation %d rejected: %s (status=%d)", e.Op, text, e.Status)
	}
	return fmt.Sprintf("OTA operation %d rejected: status=%d offset=%d", e.Op, e.Status, e.Offset)
}
