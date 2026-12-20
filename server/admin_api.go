package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
)

const (
	maxAdminRPCBytes      = 16 * 1024 * 1024
	maxAdminBinaryBytes   = 105 * 1024 * 1024
	maxAdminDownloadBytes = 100 * 1024 * 1024
	defaultReadTextLimit  = 512 * 1024
	maxReadTextLimit      = 4 * 1024 * 1024
)

type AdminHandler struct {
	cfg     *Config
	storage *Storage
	crypto  *CryptoChannel
}

func NewAdminHandler(cfg *Config, storage *Storage) *AdminHandler {
	ch, err := NewCryptoChannel(cfg.AdminSecret)
	if err != nil {
		panic(fmt.Sprintf("init admin crypto channel: %v", err))
	}
	return &AdminHandler{
		cfg:     cfg,
		storage: storage,
		crypto:  ch,
	}
}

func (a *AdminHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	sub := strings.TrimPrefix(r.URL.Path, a.cfg.AdminPath)
	var maxBody int64
	switch sub {
	case "/rpc", "/file/download":
		maxBody = maxAdminRPCBytes
	case "/file/upload":
		maxBody = maxAdminBinaryBytes
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}

	defer r.Body.Close()
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || int64(len(rawBody)) > maxBody {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	ts := r.Header.Get(headerTimestamp)
	nonce := r.Header.Get(headerNonce)
	sig := r.Header.Get(headerSignature)

	// Stealth: any failed auth returns uniform 404 without revealing endpoint presence
	if err := a.crypto.VerifyRequest(r.Method, r.URL.Path, ts, nonce, sig, rawBody, time.Now()); err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	reqAAD := buildAAD("REQ", r.Method, r.URL.Path, ts, nonce)
	respAAD := buildAAD("RESP", r.Method, r.URL.Path, ts, nonce)

	plaintext, err := a.crypto.Decrypt(rawBody, reqAAD)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	switch sub {
	case "/rpc":
		a.handleRPC(w, plaintext, respAAD)
	case "/file/upload":
		a.handleBinaryUpload(w, plaintext, respAAD)
	case "/file/download":
		a.handleBinaryDownload(w, plaintext, respAAD)
	}
}

func (a *AdminHandler) sendEncryptedJSON(w http.ResponseWriter, status int, payload any, respAAD []byte) {
	raw, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	a.sendEncryptedBytes(w, status, raw, respAAD)
}

func (a *AdminHandler) sendEncryptedBytes(w http.ResponseWriter, status int, plaintext, respAAD []byte) {
	enc, err := a.crypto.Encrypt(plaintext, respAAD)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set(headerEncScheme, encSchemeValue)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(enc)
}

func (a *AdminHandler) handleRPC(w http.ResponseWriter, plaintext, respAAD []byte) {
	var envelope struct {
		Action string          `json:"action"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(plaintext, &envelope); err != nil {
		a.sendEncryptedJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json payload"}, respAAD)
		return
	}

	data, err := a.dispatchRPC(envelope.Action, envelope.Params)
	if err != nil {
		a.sendEncryptedJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()}, respAAD)
		return
	}
	a.sendEncryptedJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data}, respAAD)
}

func (a *AdminHandler) dispatchRPC(action string, rawParams json.RawMessage) (any, error) {
	switch action {
	case "status":
		stats, err := a.storage.Stats()
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"siteTitle":          a.cfg.SiteTitle,
			"publicPrefix":       a.cfg.PublicPrefix,
			"trashRetentionDays": a.cfg.TrashRetentionDays,
			"stats":              stats,
		}, nil

	case "list":
		var p struct {
			Path      string `json:"path"`
			Recursive bool   `json:"recursive"`
			MaxDepth  int    `json:"maxDepth"`
		}
		_ = json.Unmarshal(rawParams, &p)
		if p.Recursive {
			entries, err := a.storage.ListRecursive(p.Path, p.MaxDepth)
			if err != nil {
				return nil, err
			}
			rel, _ := cleanRelPath(p.Path)
			return map[string]any{"path": rel, "recursive": true, "entries": entries}, nil
		}
		entries, err := a.storage.List(p.Path)
		if err != nil {
			return nil, err
		}
		rel, _ := cleanRelPath(p.Path)
		return map[string]any{"path": rel, "recursive": false, "entries": entries}, nil

	case "search":
		var p struct {
			Query string `json:"query"`
			Path  string `json:"path"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		entries, err := a.storage.Search(p.Query, p.Path, p.Limit)
		if err != nil {
			return nil, err
		}
		return map[string]any{"query": p.Query, "entries": entries}, nil

	case "read_text":
		var p struct {
			Path     string `json:"path"`
			MaxBytes int64  `json:"maxBytes"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		limit := p.MaxBytes
		if limit <= 0 {
			limit = defaultReadTextLimit
		}
		if limit > maxReadTextLimit {
			limit = maxReadTextLimit
		}
		f, fi, rel, err := a.storage.OpenFile(p.Path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		buf, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return nil, err
		}
		truncated := false
		if int64(len(buf)) > limit {
			buf = buf[:limit]
			truncated = true
		}
		m, _ := detectMimeAndPreview(path.Base(rel))
		return map[string]any{
			"path":      rel,
			"size":      fi.Size(),
			"mime":      m,
			"content":   string(buf),
			"truncated": truncated,
		}, nil

	case "write_text":
		var p struct {
			Path      string `json:"path"`
			Content   string `json:"content"`
			Overwrite bool   `json:"overwrite"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		rel, err := cleanRelPath(p.Path)
		if err != nil || rel == "" {
			return nil, ErrInvalidPath
		}
		dir := path.Dir(rel)
		if dir == "." || dir == "/" {
			dir = ""
		}
		base := path.Base(rel)
		entry, renamed, err := a.storage.SaveStream(dir, base, strings.NewReader(p.Content), p.Overwrite, "admin")
		if err != nil {
			return nil, err
		}
		return map[string]any{"entry": entry, "renamed": renamed}, nil

	case "mkdir":
		var p struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		entry, err := a.storage.MkdirAll(p.Path, "admin")
		if err != nil {
			return nil, err
		}
		return map[string]any{"entry": entry}, nil

	case "move_batch":
		var p struct {
			Items []struct {
				From    string  `json:"from"`
				ToDir   *string `json:"toDir"`
				NewName string  `json:"newName"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil || len(p.Items) == 0 {
			return nil, errors.New("items must be a non-empty array")
		}
		type itemResult struct {
			From  string     `json:"from"`
			OK    bool       `json:"ok"`
			Entry *FileEntry `json:"entry,omitempty"`
			Error string     `json:"error,omitempty"`
		}
		results := make([]itemResult, 0, len(p.Items))
		for _, it := range p.Items {
			var (
				entry FileEntry
				err   error
			)
			if it.ToDir == nil && strings.TrimSpace(it.NewName) != "" {
				entry, err = a.storage.Rename(it.From, it.NewName, "admin")
			} else {
				targetDir := ""
				if it.ToDir != nil {
					targetDir = *it.ToDir
				}
				entry, err = a.storage.Move(it.From, targetDir, it.NewName, "admin")
			}
			if err != nil {
				results = append(results, itemResult{From: it.From, OK: false, Error: err.Error()})
			} else {
				e := entry
				results = append(results, itemResult{From: it.From, OK: true, Entry: &e})
			}
		}
		return map[string]any{"results": results}, nil

	case "rename":
		var p struct {
			Path    string `json:"path"`
			NewName string `json:"newName"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		entry, err := a.storage.Rename(p.Path, p.NewName, "admin")
		if err != nil {
			return nil, err
		}
		return map[string]any{"entry": entry}, nil

	case "delete":
		var p struct {
			Path      string `json:"path"`
			Permanent bool   `json:"permanent"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		if p.Permanent {
			if err := a.storage.HardDelete(p.Path, "admin"); err != nil {
				return nil, err
			}
			return map[string]any{"deleted": true, "permanent": true, "path": p.Path}, nil
		}
		item, err := a.storage.SoftDelete(p.Path, "admin")
		if err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "permanent": false, "trashItem": item}, nil

	case "trash_list":
		items, err := a.storage.ListTrash()
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": items}, nil

	case "trash_restore":
		var p struct {
			ID        string `json:"id"`
			TargetDir string `json:"targetDir"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		entry, err := a.storage.RestoreTrash(p.ID, p.TargetDir, "admin")
		if err != nil {
			return nil, err
		}
		return map[string]any{"entry": entry}, nil

	case "trash_purge":
		var p struct {
			ID  string `json:"id"`
			All bool   `json:"all"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		count, err := a.storage.PurgeTrash(p.ID, p.All, "admin")
		if err != nil {
			return nil, err
		}
		return map[string]any{"purgedCount": count}, nil

	case "share_create":
		var p struct {
			Path           string `json:"path"`
			ExpiresInHours int    `json:"expiresInHours"`
			ForceNew       bool   `json:"forceNew"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		link, err := a.storage.CreateOrGetShare(p.Path, p.ExpiresInHours, p.ForceNew, "admin")
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"share":      link,
			"directPath": a.cfg.SharePrefix + "/" + link.Token,
		}, nil

	case "share_list":
		var p struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(rawParams, &p)
		shares, err := a.storage.ListShares(p.Path)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"sharePrefix": a.cfg.SharePrefix,
			"shares":      shares,
		}, nil

	case "share_revoke":
		var p struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, ErrInvalidPath
		}
		if err := a.storage.RevokeShare(p.Token, "admin"); err != nil {
			return nil, err
		}
		return map[string]any{"revoked": true, "token": p.Token}, nil

	case "audit_log":
		var p struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal(rawParams, &p)
		entries, err := a.storage.ReadAudit(p.Limit)
		if err != nil {
			return nil, err
		}
		return map[string]any{"entries": entries}, nil

	default:
		return nil, fmt.Errorf("unknown action: %s", action)
	}
}

func (a *AdminHandler) handleBinaryUpload(w http.ResponseWriter, plaintext, respAAD []byte) {
	if len(plaintext) < 4 {
		a.sendEncryptedJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid binary frame"}, respAAD)
		return
	}
	metaLen := binary.BigEndian.Uint32(plaintext[:4])
	if metaLen == 0 || int(4+metaLen) > len(plaintext) {
		a.sendEncryptedJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid binary header length"}, respAAD)
		return
	}
	var meta struct {
		Path      string `json:"path"`
		Overwrite bool   `json:"overwrite"`
	}
	if err := json.Unmarshal(plaintext[4:4+metaLen], &meta); err != nil {
		a.sendEncryptedJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid metadata json"}, respAAD)
		return
	}
	rel, err := cleanRelPath(meta.Path)
	if err != nil || rel == "" {
		a.sendEncryptedJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid target path"}, respAAD)
		return
	}
	dir := path.Dir(rel)
	if dir == "." || dir == "/" {
		dir = ""
	}
	base := path.Base(rel)
	fileBytes := plaintext[4+metaLen:]

	entry, renamed, err := a.storage.SaveStream(dir, base, bytes.NewReader(fileBytes), meta.Overwrite, "admin")
	if err != nil {
		a.sendEncryptedJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()}, respAAD)
		return
	}
	a.sendEncryptedJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"data": map[string]any{
			"entry":   entry,
			"renamed": renamed,
		},
	}, respAAD)
}

func (a *AdminHandler) handleBinaryDownload(w http.ResponseWriter, plaintext, respAAD []byte) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(plaintext, &req); err != nil {
		a.sendEncryptedJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"}, respAAD)
		return
	}
	f, fi, rel, err := a.storage.OpenFile(req.Path)
	if err != nil {
		a.sendEncryptedJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()}, respAAD)
		return
	}
	defer f.Close()

	if fi.Size() > maxAdminDownloadBytes {
		a.sendEncryptedJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "file exceeds encrypted download limit (100MB)"}, respAAD)
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		a.sendEncryptedJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()}, respAAD)
		return
	}
	m, _ := detectMimeAndPreview(path.Base(rel))
	metaBytes, _ := json.Marshal(map[string]any{
		"ok":   true,
		"path": rel,
		"name": path.Base(rel),
		"size": fi.Size(),
		"mime": m,
	})
	frame := make([]byte, 4+len(metaBytes)+len(data))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(metaBytes)))
	copy(frame[4:4+len(metaBytes)], metaBytes)
	copy(frame[4+len(metaBytes):], data)

	a.sendEncryptedBytes(w, http.StatusOK, frame, respAAD)
}
