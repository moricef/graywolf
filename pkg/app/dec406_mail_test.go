package app

import (
	"bufio"
	"net"
	"strings"
	"testing"

	"github.com/chrissnell/graywolf/pkg/configstore"
)

// A minimal SMTP server: accepts one mail without TLS nor authentication
// and returns what it received.
func fakeSMTP(t *testing.T) (string, <-chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() {
		defer ln.Close()
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { c.Write([]byte(s + "\r\n")) }
		say("220 fake")
		var all strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			all.WriteString(line)
			switch {
			case inData && line == ".\r\n":
				inData = false
				say("250 queued")
			case inData:
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
				say("250 fake")
			case strings.HasPrefix(line, "DATA"):
				inData = true
				say("354 go")
			case strings.HasPrefix(line, "QUIT"):
				say("221 bye")
				got <- all.String()
				return
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().String(), got
}

func TestSendDec406Mail(t *testing.T) {
	addr, got := fakeSMTP(t)
	c := configstore.Dec406Config{SMTPServer: addr, Recipients: "a@example.org, b@example.org"}
	if err := sendDec406Mail(c, "[TEST] Alerte_Balise_406 [SGB] f=406.0460 MHz", "Hex ID: 9C77\nPosition: 43.5°N\n"); err != nil {
		t.Fatal(err)
	}
	s := <-got
	for _, want := range []string{"RCPT TO:<a@example.org>", "RCPT TO:<b@example.org>", "Subject: [TEST] Alerte_Balise_406", "Position: 43.5\u00b0N\r\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
	if err := sendDec406Mail(configstore.Dec406Config{}, "s", "b"); err == nil {
		t.Fatal("no server accepted")
	}
}
