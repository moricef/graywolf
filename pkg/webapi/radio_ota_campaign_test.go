package webapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/radioota"
)

func TestRadioOTACampaignUsesTheStoredCredentials(t *testing.T) {
	srv, mux := newRemoteCommandTestServer(t, nil)
	created := createTestCommandCredential(t, mux)
	started := make(chan []string, 1)
	srv.otaInit.Do(func() {
		srv.radioOTA = radioota.New(t.TempDir(), func(args []string, _ io.Writer) error {
			started <- args
			return io.ErrUnexpectedEOF
		})
		srv.radioOTA.SetLauncher(srv.launchStoredRadioOTA)
	})
	path := "/api/radio-ota/" + created.TargetCall
	add := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", path+"/campaign?expected_version=new", bytes.NewReader(otaTestImage())))
		return rec
	}
	cfg := otaTestConfig()
	if rec := requestJSON(t, mux, "PUT", path+"/settings", cfg); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if rec := add(); rec.Code != 400 || !strings.Contains(rec.Body.String(), "allow campaigns") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	cfg.Campaigns = true
	if rec := requestJSON(t, mux, "PUT", path+"/settings", cfg); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"campaigns": true`) {
		t.Fatal(rec.Body.String())
	}
	if rec := add(); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := requestJSON(t, mux, "POST", "/api/radio-ota-campaign/start", nil); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	select {
	case args := <-started:
		if !strings.Contains(strings.Join(args, " "), "--expected-version new") {
			t.Fatal(args)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the campaign started nothing")
	}
	var c radioota.Campaign
	for i := 0; i < 500 && c.State != radioota.CampaignStopped; i++ {
		time.Sleep(10 * time.Millisecond)
		if err := json.Unmarshal(requestJSON(t, mux, "GET", "/api/radio-ota-campaign", nil).Body.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
	}
	if c.State != radioota.CampaignStopped || c.Steps[0].State != radioota.StepFailed {
		t.Fatalf("%+v", c)
	}
	time.Sleep(50 * time.Millisecond)
	if rec := requestJSON(t, mux, "DELETE", "/api/radio-ota-campaign", nil); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "null" {
		t.Fatal(rec.Code, rec.Body.String())
	}
}
