package dto

import (
	"strings"
	"testing"
)

func TestMessagePreferencesRFPath(t *testing.T) {
	for _, path := range []string{"", "WIDE1-1,WIDE2-2", "SOMTNP,PINAL,GRNSPK", " wide1-1 , wide2-2 ", "F4MLV-GS"} {
		t.Run(path, func(t *testing.T) {
			r := MessagePreferencesRequest{DefaultPath: path}
			if err := r.Validate(); err != nil {
				t.Fatal(err)
			}
			m := r.ToModel()
			if got := MessagePreferencesFromModel(m).DefaultPath; got != m.DefaultPath {
				t.Fatalf("path changed on read: %q -> %q", m.DefaultPath, got)
			}
			if strings.Contains(m.DefaultPath, " ") {
				t.Fatal("spaces not normalized")
			}
		})
	}
	for _, path := range []string{"WIDE2-2*", "WIDE1-1,,WIDE2-2", "WIDE1-1:", "WIDE1-1\nX,WIDE2-2", "BAD>CALL", strings.Repeat("N0CALL,", 8) + "N0CALL", strings.Repeat("A", 65)} {
		if err := (MessagePreferencesRequest{DefaultPath: path}).Validate(); err == nil {
			t.Errorf("accepted invalid path %q", path)
		}
	}
}
