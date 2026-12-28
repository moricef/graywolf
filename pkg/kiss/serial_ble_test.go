package kiss

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSerialSupervisorOpensBLEEndpointsThroughGATT(t *testing.T) {
	opened := make(chan string, 1)
	old := openBLE
	openBLE = func(_ context.Context, endpoint string, tnc2 bool) (io.ReadWriteCloser, error) {
		if tnc2 {
			t.Error("KISS opened the TNC2 GATT profile")
		}
		opened <- endpoint
		return newFakeRWC(), nil
	}
	t.Cleanup(func() { openBLE = old })
	sup := NewSerial(SerialConfig{Device: "ble://AA:BB:CC:DD:EE:FF", BaudRate: 9600, ReconnectInitMs: 10, ReconnectMaxMs: 20,
		OpenFunc: func(string, uint32) (io.ReadWriteCloser, error) {
			t.Error("BLE endpoint opened as a serial port")
			return newFakeRWC(), nil
		}}, newTestSerialServer(t, &txSinkRecorder{}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sup.run(ctx)
	select {
	case e := <-opened:
		if e != "ble://AA:BB:CC:DD:EE:FF" {
			t.Fatalf("endpoint %q", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("BLE endpoint not opened")
	}
	waitState(t, sup, StateConnected)
	cancel()
	sup.close()
	waitState(t, sup, StateStopped)
}

// Radio initialization profiles drive a serial command line; over GATT the
// radio must already be in KISS, so the supervisor refuses before connecting.
func TestSerialSupervisorRefusesInitProfileOverBLE(t *testing.T) {
	old := openBLE
	openBLE = func(context.Context, string, bool) (io.ReadWriteCloser, error) {
		t.Error("BLE opened despite an initialization profile")
		return newFakeRWC(), nil
	}
	t.Cleanup(func() { openBLE = old })
	sup := NewSerial(SerialConfig{Device: "ble://AA:BB:CC:DD:EE:FF", BaudRate: 9600, InitProfile: "kenwood",
		ReconnectInitMs: 10, ReconnectMaxMs: 20}, newTestSerialServer(t, &txSinkRecorder{}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sup.run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(sup.Status().LastError, "native initialization profile") {
		if time.Now().After(deadline) {
			t.Fatalf("status %+v", sup.Status())
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	sup.close()
}

type closeCountingRWC struct {
	*fakeRWC
	closes chan struct{}
}

func (c *closeCountingRWC) Close() error {
	c.closes <- struct{}{}
	return c.fakeRWC.Close()
}

// After a clean EOF the supervisor must close the transport itself: a BLE
// link left open keeps its notification registration and duplicates every
// notification delivered to the next session.
func TestSerialSupervisorClosesTransportAfterCleanEOF(t *testing.T) {
	closes := make(chan struct{}, 8)
	sup := NewSerial(SerialConfig{Device: "d", BaudRate: 9600, ReconnectInitMs: 10, ReconnectMaxMs: 20,
		OpenFunc: func(string, uint32) (io.ReadWriteCloser, error) {
			r := newFakeRWC()
			// Simulate the remote ending the stream without calling Close.
			go func() { time.Sleep(10 * time.Millisecond); r.once.Do(func() { close(r.closed) }) }()
			return &closeCountingRWC{fakeRWC: r, closes: closes}, nil
		}}, newTestSerialServer(t, &txSinkRecorder{}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sup.run(ctx)
	select {
	case <-closes:
	case <-time.After(2 * time.Second):
		t.Fatal("transport left open after EOF")
	}
	cancel()
	sup.close()
}
