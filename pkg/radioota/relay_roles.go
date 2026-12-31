package radioota

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// relayRoleRecord is a relay role this Graywolf has set in a station. A station
// keeps its role in flash until it is told otherwise: left in place after the
// route of the target has changed, it repeats the orders of the new route.
type relayRoleRecord struct {
	Controller string   `json:"controller"`
	Target     string   `json:"target"` // signed identity, as carried by the route
	Relay      string   `json:"relay"`  // route identity of the relay
	Recipient  string   `json:"recipient"`
	Signed     string   `json:"signed"`         // identity its control key signs
	Path       []string `json:"path,omitempty"` // relays before it, by on-air name
}

// relayRoles is the durable list of those roles. A nil list records nothing.
type relayRoles struct {
	mu   sync.Mutex
	path string
}

func (l *relayRoles) read() ([]relayRoleRecord, error) {
	b, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []relayRoleRecord
	if err = json.Unmarshal(b, &records); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(l.path), err)
	}
	return records, nil
}

// change rewrites the list without the records that drop selects, plus add.
func (l *relayRoles) change(drop func(relayRoleRecord) bool, add ...relayRoleRecord) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	records, err := l.read()
	if err != nil {
		return err
	}
	b, err := json.Marshal(append(slices.DeleteFunc(records, drop), add...))
	if err != nil {
		return err
	}
	return write(l.path, b)
}

func (r relayRoleRecord) sameRole(o relayRoleRecord) bool {
	return r.Controller == o.Controller && r.Target == o.Target && r.Relay == o.Relay
}

// requested is stored before the command goes out: its answer may be lost.
func (l *relayRoles) requested(r relayRoleRecord) error { return l.change(r.sameRole, r) }

// confirmed forgets the roles this one replaced: a station holds only one.
func (l *relayRoles) confirmed(r relayRoleRecord) error {
	return l.change(func(o relayRoleRecord) bool {
		return o.Relay == r.Relay && o.Recipient == r.Recipient && !o.sameRole(r)
	})
}

func (l *relayRoles) cleared(r relayRoleRecord) error { return l.change(r.sameRole) }

// unused lists the relays set for this target that its route no longer names.
func (l *relayRoles) unused(controller, target string, route []hop) ([]relayRoleRecord, error) {
	if l == nil {
		return nil, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	records, err := l.read()
	return slices.DeleteFunc(records, func(r relayRoleRecord) bool {
		return r.Controller != controller || r.Target != target ||
			slices.ContainsFunc(route, func(h hop) bool { return h.Call == r.Relay })
	}), err
}

// openRelayRoles creates the list, the first time, from the last route prepared
// for each station by a Graywolf that did not keep one.
func openRelayRoles(root string, jobs map[string]*Job) *relayRoles {
	l := &relayRoles{path: filepath.Join(root, "relay-roles.json")}
	if _, err := os.Stat(l.path); !errors.Is(err, os.ErrNotExist) {
		return l
	}
	var records []relayRoleRecord
	for _, j := range jobs {
		if j.Relay == "" || !j.Options.PrepareRoute {
			continue
		}
		var path []string
		for _, h := range append([]Hop{{Callsign: j.Relay, Recipient: j.RelayRecipient}}, j.Chain...) {
			rf := h.Recipient
			if rf == "" {
				rf = h.Callsign
			}
			// Both names are recorded, and equal, only for a relay that shares
			// the callsign of its target and signs with it.
			signed := h.Callsign
			if h.Recipient == h.Callsign {
				signed = j.SignedTarget
			}
			records = append(records, relayRoleRecord{Controller: j.Source, Target: j.SignedTarget, Relay: h.Callsign, Recipient: rf, Signed: signed, Path: slices.Clone(path)})
			path = append(path, rf)
		}
	}
	if len(records) > 0 {
		_ = l.change(func(relayRoleRecord) bool { return false }, records...)
	}
	return l
}

// clearUnusedRelays switches off the relays of the previous route to this
// target. One that does not answer, or refuses, does not hold back the update:
// it is reported and asked again at the next preparation.
func (e *nativeEngine) clearUnusedRelays() error {
	unused, err := e.preparation.roles.unused(e.source, e.target, e.relays())
	if err != nil {
		return err
	}
	for _, r := range unused {
		role, changed, err := e.clearRelay(r)
		if errors.Is(err, errOperatorPause) {
			return err
		}
		if err != nil {
			e.emit("unused_relay_kept", map[string]any{"recipient": r.Recipient, "signed_target": r.Signed, "error": err.Error()})
			continue
		}
		if err = e.preparation.roles.cleared(r); err != nil {
			return err
		}
		if changed {
			e.emit("unused_relay_cleared", map[string]any{"recipient": r.Recipient, "signed_target": r.Signed, "role": role})
		}
	}
	return nil
}

func (e *nativeEngine) clearRelay(r relayRoleRecord) (role string, changed bool, err error) {
	role, err = e.control(r.Recipient, r.Signed, "OTA=ROUTE?", r.Path)
	// Another role was given to this station since: it is not ours to clear.
	if err != nil || !strings.HasPrefix(role, fmt.Sprintf("OTA ROUTE RELAY %s>%s ", r.Controller, r.Target)) {
		return role, false, err
	}
	if _, err = e.control(r.Recipient, r.Signed, "OTA=ROUTE,OFF", r.Path); err != nil {
		return role, false, err
	}
	if role, err = e.control(r.Recipient, r.Signed, "OTA=ROUTE?", r.Path); err != nil {
		return role, false, err
	}
	if !strings.HasPrefix(role, "OTA ROUTE OFF KEY=") {
		return role, false, fmt.Errorf("%s still reports %s", r.Recipient, role)
	}
	return role, true, nil
}
