package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

//go:embed web/index.html web/app.css web/app.js
var webFS embed.FS

var webAssetVersion = computeAssetVersion()

func computeAssetVersion() string {
	h := sha256.New()
	for _, p := range []string{"web/app.css", "web/app.js"} {
		if b, err := webFS.ReadFile(p); err == nil {
			_, _ = h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:10]
}

type Server struct {
	cfg     *Config
	storage *Storage
	admin   *AdminHandler
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidPath), errors.Is(err, ErrInvalidMove):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件或目录不存在"})
	case errors.Is(err, ErrAlreadyExists):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "同名文件或目录已存在"})
	case errors.Is(err, ErrFileTooLarge):
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "文件超过单文件大小上限"})
	case errors.Is(err, ErrQuotaExceeded):
		writeJSON(w, http.StatusInsufficientStorage, map[string]string{"error": "网盘总容量已达上限，无法上传"})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "服务器处理失败"})
	}
}

func decodeJSONBody(r *http.Request, dst any, maxBytes int64) error {
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, maxBytes)
	dec := json.NewDecoder(limited)
	if err := dec.Decode(dst); err != nil {
		return ErrInvalidPath
	}
	return nil
}

func (s *Server) handlePublic(w http.ResponseWriter, r *http.Request) {
	prefix := s.cfg.PublicPrefix
	p := r.URL.Path

	// Exact entry URL with or without trailing slash
	if p == prefix || p == prefix+"/" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.serveIndexHTML(w, r)
		return
	}

	if !strings.HasPrefix(p, prefix+"/") {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	sub := strings.TrimPrefix(p, prefix)
	switch {
	case sub == "/assets/app.css":
		s.serveEmbeddedAsset(w, r, "web/app.css", "text/css; charset=utf-8")
	case sub == "/assets/app.js":
		s.serveEmbeddedAsset(w, r, "web/app.js", "application/javascript; charset=utf-8")
	case sub == "/api/health":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case sub == "/api/info":
		s.handlePublicInfo(w, r)
	case sub == "/api/list":
		s.handlePublicList(w, r)
	case sub == "/api/dirs":
		s.handlePublicDirs(w, r)
	case sub == "/api/upload":
		s.handlePublicUpload(w, r)
	case sub == "/api/mkdir":
		s.handlePublicMkdir(w, r)
	case sub == "/api/rename":
		s.handlePublicRename(w, r)
	case sub == "/api/move":
		s.handlePublicMove(w, r)
	case sub == "/api/delete":
		s.handlePublicDelete(w, r)
	case sub == "/api/share":
		s.handlePublicShareCreate(w, r)
	case sub == "/api/shares":
		s.handlePublicShareList(w, r)
	case sub == "/api/share/revoke":
		s.handlePublicShareRevoke(w, r)
	case sub == "/api/raw":
		s.handlePublicRaw(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Server) serveIndexHTML(w http.ResponseWriter, _ *http.Request) {
	raw, err := webFS.ReadFile("web/index.html")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	bootCfg := map[string]any{
		"basePath":       s.cfg.PublicPrefix,
		"sharePrefix":    s.cfg.SharePrefix,
		"siteTitle":      s.cfg.SiteTitle,
		"maxUploadBytes": s.cfg.MaxUploadBytes,
	}
	cfgJSON, _ := json.Marshal(bootCfg)
	html := string(raw)
	html = strings.ReplaceAll(html, "__BASE_PATH__", s.cfg.PublicPrefix)
	html = strings.ReplaceAll(html, "__ASSET_VER__", webAssetVersion)
	html = strings.ReplaceAll(html, "__SITE_TITLE__", htmlEscapeText(s.cfg.SiteTitle))
	html = strings.ReplaceAll(html, "__BOOT_CONFIG__", string(cfgJSON))

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, html)
}

func htmlEscapeText(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&#39;",
	)
	return r.Replace(s)
}

func (s *Server) serveEmbeddedAsset(w http.ResponseWriter, r *http.Request, filePath, contentType string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := webFS.ReadFile(filePath)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	if r.URL.Query().Get("v") == webAssetVersion {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *Server) handlePublicInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	stats, err := s.storage.Stats()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"siteTitle":      s.cfg.SiteTitle,
		"basePath":       s.cfg.PublicPrefix,
		"usedBytes":      stats.UsedBytes,
		"quotaBytes":     stats.QuotaBytes,
		"maxUploadBytes": stats.MaxUploadBytes,
		"fileCount":      stats.FileCount,
		"dirCount":       stats.DirCount,
	})
}

func (s *Server) handlePublicList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	dir := r.URL.Query().Get("path")
	relDir, err := cleanRelPath(dir)
	if err != nil {
		writeError(w, err)
		return
	}
	entries, err := s.storage.List(relDir)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    relDir,
		"entries": entries,
	})
}

func (s *Server) handlePublicDirs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	all, err := s.storage.ListRecursive("", 10)
	if err != nil {
		writeError(w, err)
		return
	}
	dirs := make([]string, 0, 16)
	dirs = append(dirs, "")
	for _, e := range all {
		if e.IsDir {
			dirs = append(dirs, e.Path)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"dirs": dirs})
}

func (s *Server) handlePublicUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	targetDir := r.URL.Query().Get("path")
	if _, err := cleanRelPath(targetDir); err != nil {
		writeError(w, err)
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请使用 multipart/form-data 上传文件"})
		return
	}

	type uploadedResult struct {
		Entry   FileEntry `json:"entry"`
		Renamed bool      `json:"renamed"`
	}
	var uploaded []uploadedResult

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "上传流读取中断"})
			return
		}
		filename := part.FileName()
		if filename == "" {
			_ = part.Close()
			continue
		}
		entry, renamed, saveErr := s.storage.SaveStream(targetDir, filename, part, false, "web")
		_ = part.Close()
		if saveErr != nil {
			writeError(w, saveErr)
			return
		}
		uploaded = append(uploaded, uploadedResult{Entry: entry, Renamed: renamed})
	}

	if len(uploaded) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未接收到文件"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploaded": uploaded})
}

func (s *Server) handlePublicMkdir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := decodeJSONBody(r, &req, 16*1024); err != nil {
		writeError(w, err)
		return
	}
	entry, err := s.storage.Mkdir(req.Path, req.Name, "web")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": entry})
}

func (s *Server) handlePublicRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := decodeJSONBody(r, &req, 16*1024); err != nil {
		writeError(w, err)
		return
	}
	entry, err := s.storage.Rename(req.Path, req.NewName, "web")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": entry})
}

func (s *Server) handlePublicMove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		From  string `json:"from"`
		ToDir string `json:"toDir"`
	}
	if err := decodeJSONBody(r, &req, 16*1024); err != nil {
		writeError(w, err)
		return
	}
	entry, err := s.storage.Move(req.From, req.ToDir, "", "web")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": entry})
}

func (s *Server) handlePublicDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSONBody(r, &req, 16*1024); err != nil {
		writeError(w, err)
		return
	}
	item, err := s.storage.SoftDelete(req.Path, "web")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"trashed": true,
		"name":    item.Name,
	})
}

func (s *Server) handlePublicShareCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path           string `json:"path"`
		ExpiresInHours int    `json:"expiresInHours"`
		ForceNew       bool   `json:"forceNew"`
	}
	if err := decodeJSONBody(r, &req, 16*1024); err != nil {
		writeError(w, err)
		return
	}
	link, err := s.storage.CreateOrGetShare(req.Path, req.ExpiresInHours, req.ForceNew, "web")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"share": link,
		"url":   s.cfg.SharePrefix + "/" + link.Token,
	})
}

func (s *Server) handlePublicShareList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	target := r.URL.Query().Get("path")
	shares, err := s.storage.ListShares(target)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sharePrefix": s.cfg.SharePrefix,
		"shares":      shares,
	})
}

func (s *Server) handlePublicShareRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSONBody(r, &req, 8*1024); err != nil {
		writeError(w, err)
		return
	}
	if err := s.storage.RevokeShare(req.Token, "web"); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleDirectDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, s.cfg.SharePrefix+"/")
	if rest == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	token := rest
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		token = rest[:idx]
	}

	// Count downloads only for full GET requests (not HEAD or mid-stream Range requests)
	rng := r.Header.Get("Range")
	countDL := r.Method == http.MethodGet && (rng == "" || strings.HasPrefix(rng, "bytes=0-"))

	f, fi, rel, err := s.storage.ResolveShare(token, countDL)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer f.Close()

	filename := path.Base(rel)
	encoded := url.PathEscape(filename)
	fallback := asciiFilenameFallback(filename)

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fallback, encoded))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")

	http.ServeContent(w, r, filename, fi.ModTime(), f)
}

func asciiFilenameFallback(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "download"
	}
	return out
}

func (s *Server) handlePublicRaw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	reqPath := r.URL.Query().Get("path")
	f, fi, rel, err := s.storage.OpenFile(reqPath)
	if err != nil {
		writeError(w, err)
		return
	}
	defer f.Close()

	filename := path.Base(rel)
	isDownload := r.URL.Query().Get("download") == "1"
	encoded := url.PathEscape(filename)
	fallback := asciiFilenameFallback(filename)

	if isDownload {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fallback, encoded))
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	} else {
		inlineMime := safeInlineMime(filename)
		w.Header().Set("Content-Type", inlineMime)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"; filename*=UTF-8''%s`, fallback, encoded))
		if strings.HasPrefix(inlineMime, "text/") {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		}
	}

	http.ServeContent(w, r, filename, fi.ModTime(), f)
}
