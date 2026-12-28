package tnc2link

import (
	"context"
	"io"
	"net"
	"testing"
)

func TestSerialClientOpensBLEEndpointsWithTNC2Profile(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	old := openBLE
	var endpoint string
	openBLE = func(_ context.Context, e string, tnc2 bool) (io.ReadWriteCloser, error) {
		if !tnc2 {
			t.Error("TNC2 opened the KISS GATT profile")
		}
		endpoint = e
		return local, nil
	}
	t.Cleanup(func() { openBLE = old })
	c := NewClient(ClientConfig{Transport: TransportSerial, Device: "ble://AA:BB:CC:DD:EE:FF", BaudRate: 9600})
	conn, err := c.open(context.Background())
	if err != nil || conn != local || endpoint != "ble://AA:BB:CC:DD:EE:FF" {
		t.Fatalf("open %v %v %q", conn, err, endpoint)
	}
	conn.Close()
}
