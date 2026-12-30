package webapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/radioota"
	"github.com/chrissnell/graywolf/pkg/webapi/dto"
)

func postRestore(t *testing.T, srv *Server, file []byte, password string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "backup")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(file)
	_ = mw.WriteField("password", password)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/storage/restore", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	srv.restoreStorageBackup(rec, req)
	return rec
}

func TestProtectedBackupRoundTripWithRadioOTAKeys(t *testing.T) {
	src, srcCfg, _ := newBackupTestServer(t, true)
	route := strings.Repeat("r", 43)
	srcRoot := filepath.Join(filepath.Dir(srcCfg), "radio-ota")
	if err := os.MkdirAll(srcRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "network-route.key"), []byte(route+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const password = "correct horse"
	export := func(password string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(dto.StorageBackupRequest{Password: password, IncludeHistory: true})
		rec := httptest.NewRecorder()
		src.exportProtectedStorageBackup(rec, httptest.NewRequest(http.MethodPost, "/api/storage/backup", bytes.NewReader(b)))
		return rec
	}
	if rec := export("short"); rec.Code != http.StatusBadRequest {
		t.Fatal("short password accepted", rec.Code)
	}
	rec := export(password)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), ".zip.age") {
		t.Fatal(rec.Code, rec.Header())
	}
	file := rec.Body.Bytes()
	for _, clear := range []string{route, "SQLite format 3", "graywolf.db", "KV4S-5"} {
		if bytes.Contains(file, []byte(clear)) {
			t.Fatalf("%q is readable in the protected file", clear)
		}
	}

	dst, dstCfg, _ := newBackupTestServer(t, false)
	dir := filepath.Dir(dstCfg)
	damaged := bytes.Clone(file)
	damaged[len(damaged)-40] ^= 1
	for _, c := range []struct {
		file           []byte
		password, want string
	}{{file, "", errPasswordNeeded}, {file, "wrong password", errPasswordIncorrect}, {damaged, password, "damaged"}, {file[:len(file)-100], password, "damaged"}} {
		rec := postRestore(t, dst, c.file, c.password)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.want) {
			t.Fatalf("got %d %s, want %q", rec.Code, rec.Body, c.want)
		}
	}
	for _, pattern := range []string{"*.restore", ".graywolf-*"} {
		if left, _ := filepath.Glob(filepath.Join(dir, pattern)); len(left) != 0 {
			t.Fatal("refused restore left files", left)
		}
	}

	rec = postRestore(t, dst, file, password)
	var resp dto.StorageRestoreResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.ConfigRestored || !resp.HistoryRestored || !resp.RadioOTARestored {
		t.Fatal(rec.Code, rec.Body, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".graywolf-*")); len(left) != 0 {
		t.Fatal("decrypted file left behind", left)
	}
	if _, err := os.Stat(dstCfg + configstore.PendingRestoreSuffix); err != nil {
		t.Fatal(err)
	}
	if applied, err := radioota.ApplyPendingRestore(filepath.Join(dir, "radio-ota")); !applied || err != nil {
		t.Fatal(applied, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "radio-ota", "network-route.key")); strings.TrimSpace(string(b)) != route {
		t.Fatal("route key not restored")
	}
}
