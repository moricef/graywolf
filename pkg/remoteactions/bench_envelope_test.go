//go:build bench

package remoteactions_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchEnvelopes signs the commands read on stdin, one "<target>
// <command>" per line, with the counters of the installed Graywolf. For
// radio bench scripts; the key is never printed.
func TestBenchEnvelopes(t *testing.T) {
	store, err := configstore.Open(os.Getenv("BENCH_DB"))
	if err != nil {
		t.Fatal(err)
	}
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		target, command, _ := strings.Cut(in.Text(), " ")
		envelope, _, err := commands.ReserveEnvelope(context.Background(), target, os.Getenv("BENCH_CONTROLLER"), command)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("ENVELOPE", envelope)
	}
}
