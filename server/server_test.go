package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newTestServer(t *testing.T, maxUploadBytes, maxQuotaBytes int64) (*Server, *CryptoChannel, string) {
	t.Helper()
	secretHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	secretBytes, err := hex.DecodeString(secretHex)
	if err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	cfg := &Config{
		ListenAddr:         ":0",
		PublicPrefix:       "/team-drive",
		SharePrefix:        "/d",
		AdminPath:          "/_adm_testsecretpath",
		AdminSecret:        secretBytes,
		DataDir:            t.TempDir(),
		SiteTitle:          "测试小组网盘",
		MaxUploadBytes:     maxUploadBytes,
		MaxQuotaBytes:      maxQuotaBytes,
		TrashRetentionDays: 30,
		AuditMaxEntries:    100,
	}
	storage, err := NewStorage(cfg.DataDir, cfg.MaxUploadBytes, cfg.MaxQuotaBytes, cfg.AuditMaxEntries)
	if err != nil {
		t.Fatalf("new storage: %v", err)
	}
	admin := NewAdminHandler(cfg, storage)
	srv := &Server{cfg: cfg, storage: storage, admin: admin}
	ch, err := NewCryptoChannel(secretBytes)
	if err != nil {
		t.Fatalf("new crypto: %v", err)
	}
	return srv, ch, cfg.AdminPath
}

func TestStrictPathGate(t *testing.T) {
	srv, _, _ := newTestServer(t, 1024*1024, 10*1024*1024)

	blocked := []string{"/", "/index.html", "/team-drive2", "/team-drive-extra", "/robots.txt", "/admin", "/api/list"}
	for _, p := range blocked {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("expected 404 for %q, got %d", p, rec.Code)
		}
		if rec.Header().Get("X-Robots-Tag") == "" {
			t.Errorf("expected X-Robots-Tag header on %q", p)
		}
	}

	allowed := []string{"/team-drive", "/team-drive/", "/team-drive/assets/app.css", "/team-drive/assets/app.js", "/team-drive/api/health"}
	for _, p := range allowed {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 for %q, got %d", p, rec.Code)
		}
	}
}

func TestPublicUploadCollisionSoftDeleteAndXSSSafety(t *testing.T) {
	srv, _, _ := newTestServer(t, 1024, 4096)

	upload := func(filename string, content []byte) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		_, _ = fw.Write(content)
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/team-drive/api/upload?path=", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// Upload HTML file (should succeed and be served inline as text/plain to block XSS)
	rec1 := upload("poc.html", []byte("<script>alert(1)</script>"))
	if rec1.Code != http.StatusOK {
		t.Fatalf("upload 1 failed: %d %s", rec1.Code, rec1.Body.String())
	}

	// Duplicate upload should auto-suffix instead of overwriting
	rec2 := upload("poc.html", []byte("second version"))
	if rec2.Code != http.StatusOK {
		t.Fatalf("upload 2 failed: %d", rec2.Code)
	}
	if !strings.Contains(rec2.Body.String(), "poc (1).html") {
		t.Fatalf("expected auto-renamed file, got: %s", rec2.Body.String())
	}

	// Inline raw preview of HTML must use text/plain + sandbox CSP
	rawReq := httptest.NewRequest(http.MethodGet, "/team-drive/api/raw?path=poc.html", nil)
	rawRec := httptest.NewRecorder()
	srv.ServeHTTP(rawRec, rawReq)
	if !strings.HasPrefix(rawRec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("expected text/plain for inline html, got %q", rawRec.Header().Get("Content-Type"))
	}

	// Oversized file should return 413
	recBig := upload("big.bin", bytes.Repeat([]byte("a"), 1500))
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized file, got %d", recBig.Code)
	}

	// Soft delete moves to hidden trash
	delReq := httptest.NewRequest(http.MethodPost, "/team-drive/api/delete", strings.NewReader(`{"path":"poc.html"}`))
	delRec := httptest.NewRecorder()
	srv.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("soft delete failed: %d", delRec.Code)
	}
	trashItems, err := srv.storage.ListTrash()
	if err != nil || len(trashItems) != 1 {
		t.Fatalf("expected 1 trash item, got %d (err=%v)", len(trashItems), err)
	}

	// Public API cannot browse .trash or traverse out of root
	for _, bad := range []string{".trash", ".meta", "../etc/passwd"} {
		r := httptest.NewRequest(http.MethodGet, "/team-drive/api/list?path="+bad, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for blocked path %q, got %d", bad, w.Code)
		}
	}
}

func TestEncryptedAdminChannelAndReplayProtection(t *testing.T) {
	srv, ch, adminPath := newTestServer(t, 1024*1024, 10*1024*1024)

	callEncrypted := func(subPath string, plaintext []byte, tsOverride string, nonceOverride string) (*httptest.ResponseRecorder, []byte) {
		urlPath := adminPath + subPath
		ts := tsOverride
		if ts == "" {
			ts = strconv.FormatInt(time.Now().Unix(), 10)
		}
		nonce := nonceOverride
		if nonce == "" {
			nonce = randomHex(16)
		}
		reqAAD := buildAAD("REQ", http.MethodPost, urlPath, ts, nonce)
		respAAD := buildAAD("RESP", http.MethodPost, urlPath, ts, nonce)
		encBody, err := ch.Encrypt(plaintext, reqAAD)
		if err != nil {
			t.Fatalf("encrypt: %v", err)
		}
		sig := hex.EncodeToString(ch.computeSignature(http.MethodPost, urlPath, ts, nonce, encBody))

		req := httptest.NewRequest(http.MethodPost, urlPath, bytes.NewReader(encBody))
		req.Header.Set(headerTimestamp, ts)
		req.Header.Set(headerNonce, nonce)
		req.Header.Set(headerSignature, sig)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			return rec, nil
		}
		rawResp, _ := io.ReadAll(rec.Body)
		plainResp, err := ch.Decrypt(rawResp, respAAD)
		if err != nil {
			t.Fatalf("decrypt response: %v", err)
		}
		return rec, plainResp
	}

	// 1. Write text via encrypted RPC
	rpcPayload := []byte(`{"action":"write_text","params":{"path":"notes/hello.md","content":"# Hello Group","overwrite":true}}`)
	fixedTS := strconv.FormatInt(time.Now().Unix(), 10)
	fixedNonce := randomHex(16)
	rec, plain := callEncrypted("/rpc", rpcPayload, fixedTS, fixedNonce)
	if rec.Code != http.StatusOK || !strings.Contains(string(plain), `"ok":true`) {
		t.Fatalf("write_text failed: code=%d resp=%s", rec.Code, string(plain))
	}

	// 2. Replay with same timestamp + nonce MUST be rejected with 404
	replayRec, _ := callEncrypted("/rpc", rpcPayload, fixedTS, fixedNonce)
	if replayRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on replay attack, got %d", replayRec.Code)
	}

	// 3. Stale timestamp (>60s) MUST be rejected with 404
	staleTS := strconv.FormatInt(time.Now().Unix()-180, 10)
	staleRec, _ := callEncrypted("/rpc", rpcPayload, staleTS, "")
	if staleRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on stale timestamp, got %d", staleRec.Code)
	}

	// 4. Encrypted binary upload & download round-trip
	binData := []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x42}
	metaJSON := []byte(`{"path":"bin/sample.dat","overwrite":true}`)
	frame := make([]byte, 4+len(metaJSON)+len(binData))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(metaJSON)))
	copy(frame[4:4+len(metaJSON)], metaJSON)
	copy(frame[4+len(metaJSON):], binData)

	upRec, upResp := callEncrypted("/file/upload", frame, "", "")
	if upRec.Code != http.StatusOK || !strings.Contains(string(upResp), `"ok":true`) {
		t.Fatalf("binary upload failed: %d %s", upRec.Code, string(upResp))
	}

	dlRec, dlPlain := callEncrypted("/file/download", []byte(`{"path":"bin/sample.dat"}`), "", "")
	if dlRec.Code != http.StatusOK {
		t.Fatalf("binary download failed: %d", dlRec.Code)
	}
	ml := binary.BigEndian.Uint32(dlPlain[:4])
	gotData := dlPlain[4+ml:]
	if !bytes.Equal(gotData, binData) {
		t.Fatalf("binary mismatch: got %x want %x", gotData, binData)
	}

	// 5. Soft delete + trash_list + trash_restore
	_, _ = callEncrypted("/rpc", []byte(`{"action":"delete","params":{"path":"notes/hello.md","permanent":false}}`), "", "")
	_, listTrashResp := callEncrypted("/rpc", []byte(`{"action":"trash_list","params":{}}`), "", "")
	var tr struct {
		OK   bool `json:"ok"`
		Data struct {
			Items []TrashItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listTrashResp, &tr); err != nil || len(tr.Data.Items) != 1 {
		t.Fatalf("expected 1 trash item, got %s", string(listTrashResp))
	}

	restoreReq, _ := json.Marshal(map[string]any{
		"action": "trash_restore",
		"params": map[string]any{"id": tr.Data.Items[0].ID},
	})
	_, restoreResp := callEncrypted("/rpc", restoreReq, "", "")
	if !strings.Contains(string(restoreResp), `"notes/hello.md"`) {
		t.Fatalf("expected restored path notes/hello.md, got %s", string(restoreResp))
	}
}

func TestDirectShareLinkLifecycle(t *testing.T) {
	srv, _, _ := newTestServer(t, 1024*1024, 10*1024*1024)
	if _, _, err := srv.storage.SaveStream("docs", "guide.txt", strings.NewReader("direct-download-payload"), true, "web"); err != nil {
		t.Fatalf("save file: %v", err)
	}

	// Create direct share via public web API
	req := httptest.NewRequest(http.MethodPost, "/team-drive/api/share", strings.NewReader(`{"path":"docs/guide.txt"}`))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create share failed: %d %s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		Share ShareLink `json:"share"`
		URL   string    `json:"url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil || !strings.HasPrefix(createResp.URL, "/d/") {
		t.Fatalf("unexpected share response: %s", rec.Body.String())
	}

	// Direct download triggers attachment without exposing /team-drive
	dlReq := httptest.NewRequest(http.MethodGet, createResp.URL, nil)
	dlRec := httptest.NewRecorder()
	srv.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK {
		t.Fatalf("direct download failed: %d", dlRec.Code)
	}
	if dlRec.Body.String() != "direct-download-payload" {
		t.Fatalf("unexpected body: %q", dlRec.Body.String())
	}
	if !strings.HasPrefix(dlRec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected attachment disposition, got %q", dlRec.Header().Get("Content-Disposition"))
	}

	// Invalid token returns 404
	badRec := httptest.NewRecorder()
	srv.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/d/invalidtoken1234", nil))
	if badRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for invalid share token, got %d", badRec.Code)
	}

	// Renaming shared file preserves working direct link
	if _, err := srv.storage.Rename("docs/guide.txt", "handbook.txt", "web"); err != nil {
		t.Fatalf("rename failed: %v", err)
	}
	dlAfterRename := httptest.NewRecorder()
	srv.ServeHTTP(dlAfterRename, httptest.NewRequest(http.MethodGet, createResp.URL, nil))
	if dlAfterRename.Code != http.StatusOK || !strings.Contains(dlAfterRename.Header().Get("Content-Disposition"), "handbook.txt") {
		t.Fatalf("share should follow renamed file: code=%d disp=%q", dlAfterRename.Code, dlAfterRename.Header().Get("Content-Disposition"))
	}

	// Revoking immediately blocks direct download
	revRec := httptest.NewRecorder()
	srv.ServeHTTP(revRec, httptest.NewRequest(http.MethodPost, "/team-drive/api/share/revoke", strings.NewReader(`{"token":"`+createResp.Share.Token+`"}`)))
	if revRec.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d", revRec.Code)
	}
	afterRevoke := httptest.NewRecorder()
	srv.ServeHTTP(afterRevoke, httptest.NewRequest(http.MethodGet, createResp.URL, nil))
	if afterRevoke.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after revoke, got %d", afterRevoke.Code)
	}
}
