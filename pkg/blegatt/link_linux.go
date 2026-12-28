//go:build linux && !android

// Package blegatt exposes a BlueZ radio data service as a byte stream.
package blegatt

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	bluez = "org.bluez"
	dev   = bluez + ".Device1"
	char  = bluez + ".GattCharacteristic1"
	props = "org.freedesktop.DBus.Properties"
)

type objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
type profile struct{ service, notify, write string }

var kissProfile = profile{"00000001-ba2a-46c9-ae49-01b0961f68bb", "00000003-ba2a-46c9-ae49-01b0961f68bb", "00000002-ba2a-46c9-ae49-01b0961f68bb"}
var bl1Profile = profile{"0000ff00-0000-1000-8000-00805f9b34fb", "0000ff01-0000-1000-8000-00805f9b34fb", "0000ff02-0000-1000-8000-00805f9b34fb"}
var tnc2Profile = profile{"6e400001-b5a3-f393-e0a9-e50e24dcca9e", "6e400003-b5a3-f393-e0a9-e50e24dcca9e", "6e400002-b5a3-f393-e0a9-e50e24dcca9e"}

func snapshot(ctx context.Context, b *dbus.Conn) (objects, error) {
	var o objects
	err := b.Object(bluez, "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&o)
	return o, err
}
func devicePath(o objects, mac string) dbus.ObjectPath {
	for p, i := range o {
		if a, _ := i[dev]["Address"].Value().(string); strings.EqualFold(a, mac) {
			return p
		}
	}
	return ""
}
func findChars(o objects, device dbus.ObjectPath, p profile) (rx, tx dbus.ObjectPath, mode string) {
	for s, i := range o {
		svc := i[bluez+".GattService1"]
		if svc["Device"].Value() != device || svc["UUID"].Value() != p.service {
			continue
		}
		for path, j := range o {
			c := j[char]
			if c["Service"].Value() != s {
				continue
			}
			flags, _ := c["Flags"].Value().([]string)
			for _, f := range flags {
				if c["UUID"].Value() == p.notify && f == "notify" {
					rx = path
				}
				if c["UUID"].Value() == p.write {
					if f == "write" {
						tx = path
						mode = "request"
					} else if f == "write-without-response" && mode == "" {
						tx = path
						mode = "command"
					}
				}
			}
		}
		if rx != "" && tx != "" {
			return
		}
		rx, tx, mode = "", "", ""
	}
	return
}
func wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(250 * time.Millisecond):
		return nil
	}
}
func discover(ctx context.Context, b *dbus.Conn, mac string) (dbus.ObjectPath, error) {
	o, err := snapshot(ctx, b)
	if err != nil {
		return "", err
	}
	if p := devicePath(o, mac); p != "" {
		return p, nil
	}
	started := false
	for p, i := range o {
		if i[bluez+".Adapter1"]["Powered"].Value() == true {
			a := b.Object(bluez, p)
			if err := a.CallWithContext(ctx, bluez+".Adapter1.StartDiscovery", 0).Err; err != nil {
				return "", err
			}
			defer func() {
				c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				a.CallWithContext(c, bluez+".Adapter1.StopDiscovery", 0)
			}()
			started = true
		}
	}
	if !started {
		return "", fmt.Errorf("BlueZ has no powered adapter")
	}
	for {
		if err := wait(ctx); err != nil {
			return "", fmt.Errorf("discover %s: %w", mac, err)
		}
		o, err = snapshot(ctx, b)
		if err != nil {
			return "", err
		}
		if p := devicePath(o, mac); p != "" {
			return p, nil
		}
	}
}

type link struct {
	bus            *dbus.Conn
	device, rx, tx dbus.ObjectPath
	mode           string
	owned          bool
	writeValue     func(context.Context, []byte) error
	release        func(context.Context)
	once           sync.Once
	stop           chan struct{}
	chunks         chan []byte
	pending        []byte
	writeMu        sync.Mutex
}

func Open(parent context.Context, endpoint string, tnc2 bool) (_ io.ReadWriteCloser, err error) {
	mac := strings.TrimPrefix(endpoint, "ble://")
	addr, err := net.ParseMAC(mac)
	if err != nil || len(addr) != 6 {
		return nil, fmt.Errorf("expected ble://AA:BB:CC:DD:EE:FF")
	}
	ctx, cancel := context.WithTimeout(parent, 18*time.Second)
	defer cancel()
	b, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	l := &link{bus: b, stop: make(chan struct{}), chunks: make(chan []byte, 128)}
	l.bind()
	defer func() {
		if err != nil {
			l.Close()
		}
	}()
	l.device, err = discover(ctx, b, addr.String())
	if err != nil {
		return nil, err
	}
	d := b.Object(bluez, l.device)
	var connected dbus.Variant
	if err = d.CallWithContext(ctx, props+".Get", 0, dev, "Connected").Store(&connected); err != nil {
		return nil, err
	}
	if connected.Value() != true {
		if err = d.CallWithContext(ctx, dev+".Connect", 0).Err; err != nil {
			return nil, err
		}
		l.owned = true
	}
	profiles := []profile{kissProfile, bl1Profile}
	if tnc2 {
		profiles = []profile{tnc2Profile}
	}
	for {
		o, e := snapshot(ctx, b)
		if e != nil {
			return nil, e
		}
		if o[l.device][dev]["ServicesResolved"].Value() == true {
			for _, p := range profiles {
				l.rx, l.tx, l.mode = findChars(o, l.device, p)
				if l.tx != "" {
					break
				}
			}
			if l.tx == "" {
				return nil, fmt.Errorf("radio has no compatible GATT data service for this interface")
			}
			break
		}
		if err = wait(ctx); err != nil {
			return nil, err
		}
	}
	signals := make(chan *dbus.Signal, 128)
	b.Signal(signals)
	if err = b.AddMatchSignalContext(ctx, dbus.WithMatchSender(bluez), dbus.WithMatchPathNamespace(l.device), dbus.WithMatchInterface(props), dbus.WithMatchMember("PropertiesChanged")); err != nil {
		return nil, err
	}
	if err = b.Object(bluez, l.rx).CallWithContext(ctx, char+".StartNotify", 0).Err; err != nil {
		return nil, err
	}
	l.bind()
	go l.receive(signals)
	return l, nil
}

// bind routes writes and release through BlueZ; tests replace both.
func (l *link) bind() {
	opts := map[string]dbus.Variant{"type": dbus.MakeVariant(l.mode)}
	l.writeValue = func(ctx context.Context, b []byte) error {
		return l.bus.Object(bluez, l.tx).CallWithContext(ctx, char+".WriteValue", 0, b, opts).Err
	}
	l.release = func(ctx context.Context) {
		if l.owned {
			l.bus.Object(bluez, l.device).CallWithContext(ctx, dev+".Disconnect", 0)
		}
		l.bus.Close()
	}
}

func (l *link) receive(signals <-chan *dbus.Signal) {
	// Release BlueZ as soon as the stream ends, even if the caller never
	// closes the link after EOF.
	defer l.Close()
	defer close(l.chunks)
	for {
		select {
		case <-l.stop:
			return
		case sig, ok := <-signals:
			if !ok {
				return
			}
			if len(sig.Body) < 2 {
				continue
			}
			changes, _ := sig.Body[1].(map[string]dbus.Variant)
			if sig.Path == l.device && changes["Connected"].Value() == false {
				return
			}
			if sig.Path != l.rx {
				continue
			}
			if v, ok := changes["Value"].Value().([]byte); ok && len(v) > 0 {
				select {
				case l.chunks <- v:
				case <-l.stop:
					return
				default:
					return
				}
			}
		}
	}
}
func (l *link) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(l.pending) == 0 {
		var ok bool
		l.pending, ok = <-l.chunks
		if !ok {
			return 0, io.EOF
		}
	}
	n := copy(p, l.pending)
	l.pending = l.pending[n:]
	return n, nil
}
func (l *link) Write(p []byte) (int, error) {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for n := 0; n < len(p); {
		end := min(n+20, len(p))
		if err := l.writeValue(ctx, p[n:end]); err != nil {
			l.Close()
			return n, err
		}
		n = end
	}
	return len(p), nil
}
func (l *link) Close() error {
	l.once.Do(func() {
		close(l.stop)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		l.release(ctx)
	})
	return nil
}
