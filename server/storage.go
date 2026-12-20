package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	internalTrashDir = ".trash"
	internalMetaDir  = ".meta"
	internalTmpDir   = ".meta/tmp"
	auditLogFilename = ".meta/audit.jsonl"
)

var (
	ErrInvalidPath   = errors.New("invalid path")
	ErrNotFound      = errors.New("not found")
	ErrAlreadyExists = errors.New("already exists")
	ErrFileTooLarge  = errors.New("file exceeds maximum upload size")
	ErrQuotaExceeded = errors.New("storage quota exceeded")
	ErrInvalidMove   = errors.New("cannot move directory into itself")
)

type FileEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDir       bool   `json:"isDir"`
	Size        int64  `json:"size"`
	ModTime     int64  `json:"modTime"`
	Mime        string `json:"mime,omitempty"`
	PreviewType string `json:"previewType,omitempty"`
}

type TrashItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	OriginalPath string `json:"originalPath"`
	StoredName   string `json:"storedName"`
	IsDir        bool   `json:"isDir"`
	Size         int64  `json:"size"`
	DeletedAt    int64  `json:"deletedAt"`
}

type AuditEntry struct {
	Time   int64  `json:"time"`
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Target string `json:"target"`
	Detail string `json:"detail,omitempty"`
}

type StorageStats struct {
	UsedBytes      int64 `json:"usedBytes"`
	FilesBytes     int64 `json:"filesBytes"`
	TrashBytes     int64 `json:"trashBytes"`
	QuotaBytes     int64 `json:"quotaBytes"`
	FileCount      int   `json:"fileCount"`
	DirCount       int   `json:"dirCount"`
	TrashCount     int   `json:"trashCount"`
	MaxUploadBytes int64 `json:"maxUploadBytes"`
}

type Storage struct {
	root           string
	maxUploadBytes int64
	maxQuotaBytes  int64
	auditMax       int

	mu      sync.Mutex
	auditMu sync.Mutex
	shareMu sync.Mutex
	shares  map[string]*ShareLink
}

func NewStorage(root string, maxUploadBytes, maxQuotaBytes int64, auditMax int) (*Storage, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, sub := range []string{"", internalTrashDir, internalMetaDir, internalTmpDir} {
		dir := filepath.Join(absRoot, filepath.FromSlash(sub))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create storage dir %s: %w", dir, err)
		}
	}
	return &Storage{
		root:           absRoot,
		maxUploadBytes: maxUploadBytes,
		maxQuotaBytes:  maxQuotaBytes,
		auditMax:       auditMax,
	}, nil
}

func isReservedSegment(seg string) bool {
	return seg == "" || seg == "." || seg == ".." || seg == internalTrashDir || seg == internalMetaDir
}

func validateName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 255 {
		return "", ErrInvalidPath
	}
	if strings.ContainsAny(trimmed, "/\\\x00") || isReservedSegment(trimmed) {
		return "", ErrInvalidPath
	}
	return trimmed, nil
}

// cleanRelPath normalizes a user-supplied logical path to "" (root) or "a/b/c".
// Rejects traversal segments and internal reserved directories (.trash, .meta).
func cleanRelPath(raw string) (string, error) {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if strings.ContainsRune(raw, '\x00') {
		return "", ErrInvalidPath
	}
	if raw == "" || raw == "/" {
		return "", nil
	}
	parts := strings.Split(raw, "/")
	out := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", ErrInvalidPath
		}
		if len(out) == 0 && (seg == internalTrashDir || seg == internalMetaDir) {
			return "", ErrInvalidPath
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/"), nil
}

func (s *Storage) resolvePath(raw string) (string, string, error) {
	rel, err := cleanRelPath(raw)
	if err != nil {
		return "", "", err
	}
	full := s.root
	if rel != "" {
		full = filepath.Join(s.root, filepath.FromSlash(rel))
	}
	if full != s.root && !strings.HasPrefix(full, s.root+string(filepath.Separator)) {
		return "", "", ErrInvalidPath
	}
	return rel, full, nil
}

func detectMimeAndPreview(filename string) (string, string) {
	ext := strings.ToLower(path.Ext(filename))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".ico", ".avif":
		m := mime.TypeByExtension(ext)
		if m == "" {
			m = "image/octet-stream"
		}
		return m, "image"
	case ".pdf":
		return "application/pdf", "pdf"
	case ".mp4", ".webm", ".mov", ".m4v":
		m := mime.TypeByExtension(ext)
		if m == "" {
			m = "video/mp4"
		}
		return m, "video"
	case ".mp3", ".wav", ".ogg", ".m4a", ".flac", ".aac":
		m := mime.TypeByExtension(ext)
		if m == "" {
			m = "audio/mpeg"
		}
		return m, "audio"
	case ".md", ".markdown":
		return "text/plain; charset=utf-8", "markdown"
	case ".txt", ".log", ".json", ".yaml", ".yml", ".toml", ".ini", ".conf", ".csv",
		".go", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".py", ".java", ".c", ".h", ".cpp", ".hpp", ".rs",
		".sh", ".bash", ".zsh", ".css", ".sql", ".xml", ".html", ".htm", ".svg", ".env", ".gitignore":
		return "text/plain; charset=utf-8", "text"
	default:
		m := mime.TypeByExtension(ext)
		if m == "" {
			m = "application/octet-stream"
		}
		return m, ""
	}
}

// safeInlineMime prevents stored XSS by serving HTML/SVG/XML/JS as plain text when previewed inline.
func safeInlineMime(filename string) string {
	ext := strings.ToLower(path.Ext(filename))
	switch ext {
	case ".html", ".htm", ".xhtml", ".svg", ".xml", ".js", ".mjs", ".cjs", ".css", ".md", ".markdown", ".json", ".yaml", ".yml", ".csv", ".txt", ".log":
		return "text/plain; charset=utf-8"
	}
	m, _ := detectMimeAndPreview(filename)
	return m
}

func (s *Storage) List(rawDir string) ([]FileEntry, error) {
	relDir, fullDir, err := s.resolvePath(rawDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(fullDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrInvalidPath
	}

	dirEntries, err := os.ReadDir(fullDir)
	if err != nil {
		return nil, err
	}
	entries := make([]FileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if relDir == "" && (name == internalTrashDir || name == internalMetaDir) {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		entryPath := name
		if relDir != "" {
			entryPath = relDir + "/" + name
		}
		fe := FileEntry{
			Name:    name,
			Path:    entryPath,
			IsDir:   fi.IsDir(),
			Size:    fi.Size(),
			ModTime: fi.ModTime().Unix(),
		}
		if fi.IsDir() {
			fe.Size = 0
		} else {
			fe.Mime, fe.PreviewType = detectMimeAndPreview(name)
		}
		entries = append(entries, fe)
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

func (s *Storage) ListRecursive(rawDir string, maxDepth int) ([]FileEntry, error) {
	if maxDepth <= 0 {
		maxDepth = 8
	}
	relDir, fullDir, err := s.resolvePath(rawDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(fullDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrInvalidPath
	}

	var result []FileEntry
	baseDepth := 0
	if relDir != "" {
		baseDepth = strings.Count(relDir, "/") + 1
	}

	err = filepath.WalkDir(fullDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == fullDir {
			return nil
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == internalTrashDir || rel == internalMetaDir ||
			strings.HasPrefix(rel, internalTrashDir+"/") || strings.HasPrefix(rel, internalMetaDir+"/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		depth := strings.Count(rel, "/") + 1 - baseDepth
		if depth > maxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		fe := FileEntry{
			Name:    d.Name(),
			Path:    rel,
			IsDir:   fi.IsDir(),
			Size:    fi.Size(),
			ModTime: fi.ModTime().Unix(),
		}
		if fi.IsDir() {
			fe.Size = 0
		} else {
			fe.Mime, fe.PreviewType = detectMimeAndPreview(d.Name())
		}
		result = append(result, fe)
		return nil
	})
	return result, err
}

func (s *Storage) Search(query string, rawDir string, limit int) ([]FileEntry, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return []FileEntry{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	all, err := s.ListRecursive(rawDir, 12)
	if err != nil {
		return nil, err
	}
	matches := make([]FileEntry, 0)
	for _, e := range all {
		if strings.Contains(strings.ToLower(e.Name), q) || strings.Contains(strings.ToLower(e.Path), q) {
			matches = append(matches, e)
			if len(matches) >= limit {
				break
			}
		}
	}
	return matches, nil
}

func (s *Storage) Stats() (StorageStats, error) {
	stats := StorageStats{
		QuotaBytes:     s.maxQuotaBytes,
		MaxUploadBytes: s.maxUploadBytes,
	}
	err := filepath.WalkDir(s.root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == s.root {
			return nil
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == internalMetaDir || strings.HasPrefix(rel, internalMetaDir+"/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == internalTrashDir {
			return nil
		}
		inTrash := strings.HasPrefix(rel, internalTrashDir+"/")
		if inTrash {
			if !d.IsDir() {
				if strings.HasSuffix(d.Name(), ".meta.json") {
					stats.TrashCount++
				} else if fi, err := d.Info(); err == nil {
					stats.TrashBytes += fi.Size()
				}
			}
			return nil
		}
		if d.IsDir() {
			stats.DirCount++
		} else {
			stats.FileCount++
			if fi, err := d.Info(); err == nil {
				stats.FilesBytes += fi.Size()
			}
		}
		return nil
	})
	stats.UsedBytes = stats.FilesBytes + stats.TrashBytes
	return stats, err
}

func uniquePath(dir, name string) (string, string) {
	candidate := filepath.Join(dir, name)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return name, candidate
	}
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		base = name
		ext = ""
	}
	for i := 1; i < 10000; i++ {
		altName := fmt.Sprintf("%s (%d)%s", base, i, ext)
		altFull := filepath.Join(dir, altName)
		if _, err := os.Stat(altFull); os.IsNotExist(err) {
			return altName, altFull
		}
	}
	suffix := randomHex(4)
	altName := fmt.Sprintf("%s (%s)%s", base, suffix, ext)
	return altName, filepath.Join(dir, altName)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SaveStream streams data directly into a temporary file, enforcing single-file and total quota limits,
// then atomically moves it into targetDir. If overwrite is false, colliding filenames get an auto-suffix.
func (s *Storage) SaveStream(rawDir, rawFilename string, r io.Reader, overwrite bool, actor string) (FileEntry, bool, error) {
	relDir, fullDir, err := s.resolvePath(rawDir)
	if err != nil {
		return FileEntry{}, false, err
	}
	filename, err := validateName(filepath.Base(strings.ReplaceAll(rawFilename, "\\", "/")))
	if err != nil {
		return FileEntry{}, false, err
	}
	if err := os.MkdirAll(fullDir, 0o755); err != nil {
		return FileEntry{}, false, err
	}

	stats, err := s.Stats()
	if err != nil {
		return FileEntry{}, false, err
	}
	remainingQuota := s.maxQuotaBytes - stats.UsedBytes
	if remainingQuota <= 0 {
		return FileEntry{}, false, ErrQuotaExceeded
	}

	tmpPath := filepath.Join(s.root, filepath.FromSlash(internalTmpDir), "up_"+randomHex(12))
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return FileEntry{}, false, err
	}
	cleanupTmp := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	maxAllowed := s.maxUploadBytes
	quotaBound := false
	if remainingQuota < maxAllowed {
		maxAllowed = remainingQuota
		quotaBound = true
	}

	buf := make([]byte, 64*1024)
	var written int64
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxAllowed {
				cleanupTmp()
				if quotaBound && written <= s.maxUploadBytes {
					return FileEntry{}, false, ErrQuotaExceeded
				}
				return FileEntry{}, false, ErrFileTooLarge
			}
			if _, wErr := tmpFile.Write(buf[:n]); wErr != nil {
				cleanupTmp()
				return FileEntry{}, false, wErr
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			cleanupTmp()
			return FileEntry{}, false, readErr
		}
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return FileEntry{}, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	finalName := filename
	finalFull := filepath.Join(fullDir, filename)
	renamed := false
	if !overwrite {
		finalName, finalFull = uniquePath(fullDir, filename)
		renamed = finalName != filename
	}

	if err := os.Rename(tmpPath, finalFull); err != nil {
		_ = os.Remove(tmpPath)
		return FileEntry{}, false, err
	}

	fi, err := os.Stat(finalFull)
	if err != nil {
		return FileEntry{}, renamed, err
	}
	finalRel := finalName
	if relDir != "" {
		finalRel = relDir + "/" + finalName
	}
	m, pt := detectMimeAndPreview(finalName)
	entry := FileEntry{
		Name:        finalName,
		Path:        finalRel,
		IsDir:       false,
		Size:        fi.Size(),
		ModTime:     fi.ModTime().Unix(),
		Mime:        m,
		PreviewType: pt,
	}
	s.AppendAudit(actor, "upload", finalRel, fmt.Sprintf("%d bytes", fi.Size()))
	return entry, renamed, nil
}

func (s *Storage) Mkdir(rawParent, rawName, actor string) (FileEntry, error) {
	relParent, fullParent, err := s.resolvePath(rawParent)
	if err != nil {
		return FileEntry{}, err
	}
	name, err := validateName(rawName)
	if err != nil {
		return FileEntry{}, err
	}
	full := filepath.Join(fullParent, name)
	if _, err := os.Stat(full); err == nil {
		return FileEntry{}, ErrAlreadyExists
	}
	if err := os.Mkdir(full, 0o755); err != nil {
		return FileEntry{}, err
	}
	fi, err := os.Stat(full)
	if err != nil {
		return FileEntry{}, err
	}
	rel := name
	if relParent != "" {
		rel = relParent + "/" + name
	}
	s.AppendAudit(actor, "mkdir", rel, "")
	return FileEntry{
		Name:    name,
		Path:    rel,
		IsDir:   true,
		Size:    0,
		ModTime: fi.ModTime().Unix(),
	}, nil
}

func (s *Storage) MkdirAll(rawPath, actor string) (FileEntry, error) {
	rel, full, err := s.resolvePath(rawPath)
	if err != nil || rel == "" {
		return FileEntry{}, ErrInvalidPath
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		return FileEntry{}, err
	}
	fi, err := os.Stat(full)
	if err != nil {
		return FileEntry{}, err
	}
	s.AppendAudit(actor, "mkdir", rel, "")
	return FileEntry{
		Name:    path.Base(rel),
		Path:    rel,
		IsDir:   true,
		Size:    0,
		ModTime: fi.ModTime().Unix(),
	}, nil
}

func (s *Storage) Rename(rawPath, rawNewName, actor string) (FileEntry, error) {
	rel, full, err := s.resolvePath(rawPath)
	if err != nil || rel == "" {
		return FileEntry{}, ErrInvalidPath
	}
	newName, err := validateName(rawNewName)
	if err != nil {
		return FileEntry{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(full); os.IsNotExist(err) {
		return FileEntry{}, ErrNotFound
	}
	parentFull := filepath.Dir(full)
	targetFull := filepath.Join(parentFull, newName)
	if targetFull == full {
		fi, err := os.Stat(full)
		if err != nil {
			return FileEntry{}, err
		}
		m, pt := "", ""
		sz := int64(0)
		if !fi.IsDir() {
			m, pt = detectMimeAndPreview(newName)
			sz = fi.Size()
		}
		return FileEntry{Name: newName, Path: rel, IsDir: fi.IsDir(), Size: sz, ModTime: fi.ModTime().Unix(), Mime: m, PreviewType: pt}, nil
	}
	if _, err := os.Stat(targetFull); err == nil {
		return FileEntry{}, ErrAlreadyExists
	}
	if err := os.Rename(full, targetFull); err != nil {
		return FileEntry{}, err
	}
	fi, err := os.Stat(targetFull)
	if err != nil {
		return FileEntry{}, err
	}
	parentRel := path.Dir(rel)
	newRel := newName
	if parentRel != "." && parentRel != "/" {
		newRel = parentRel + "/" + newName
	}
	m, pt := "", ""
	sz := int64(0)
	if !fi.IsDir() {
		m, pt = detectMimeAndPreview(newName)
		sz = fi.Size()
	}
	s.UpdateSharePaths(rel, newRel)
	s.AppendAudit(actor, "rename", rel, "-> "+newRel)
	return FileEntry{
		Name:        newName,
		Path:        newRel,
		IsDir:       fi.IsDir(),
		Size:        sz,
		ModTime:     fi.ModTime().Unix(),
		Mime:        m,
		PreviewType: pt,
	}, nil
}

func (s *Storage) Move(rawFrom, rawToDir, newName, actor string) (FileEntry, error) {
	relFrom, fullFrom, err := s.resolvePath(rawFrom)
	if err != nil || relFrom == "" {
		return FileEntry{}, ErrInvalidPath
	}
	relToDir, fullToDir, err := s.resolvePath(rawToDir)
	if err != nil {
		return FileEntry{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	srcInfo, err := os.Stat(fullFrom)
	if err != nil {
		if os.IsNotExist(err) {
			return FileEntry{}, ErrNotFound
		}
		return FileEntry{}, err
	}
	if err := os.MkdirAll(fullToDir, 0o755); err != nil {
		return FileEntry{}, err
	}
	if srcInfo.IsDir() {
		if relToDir == relFrom || strings.HasPrefix(relToDir, relFrom+"/") {
			return FileEntry{}, ErrInvalidMove
		}
	}

	targetBase := path.Base(relFrom)
	if strings.TrimSpace(newName) != "" {
		targetBase, err = validateName(newName)
		if err != nil {
			return FileEntry{}, err
		}
	}
	targetRel := targetBase
	if relToDir != "" {
		targetRel = relToDir + "/" + targetBase
	}
	if targetRel == relFrom {
		m, pt := "", ""
		sz := int64(0)
		if !srcInfo.IsDir() {
			m, pt = detectMimeAndPreview(targetBase)
			sz = srcInfo.Size()
		}
		return FileEntry{Name: targetBase, Path: targetRel, IsDir: srcInfo.IsDir(), Size: sz, ModTime: srcInfo.ModTime().Unix(), Mime: m, PreviewType: pt}, nil
	}

	finalName, targetFull := uniquePath(fullToDir, targetBase)
	if err := os.Rename(fullFrom, targetFull); err != nil {
		return FileEntry{}, err
	}
	fi, err := os.Stat(targetFull)
	if err != nil {
		return FileEntry{}, err
	}
	finalRel := finalName
	if relToDir != "" {
		finalRel = relToDir + "/" + finalName
	}
	m, pt := "", ""
	sz := int64(0)
	if !fi.IsDir() {
		m, pt = detectMimeAndPreview(finalName)
		sz = fi.Size()
	}
	s.UpdateSharePaths(relFrom, finalRel)
	s.AppendAudit(actor, "move", relFrom, "-> "+finalRel)
	return FileEntry{
		Name:        finalName,
		Path:        finalRel,
		IsDir:       fi.IsDir(),
		Size:        sz,
		ModTime:     fi.ModTime().Unix(),
		Mime:        m,
		PreviewType: pt,
	}, nil
}

func dirSize(p string) int64 {
	var total int64
	_ = filepath.WalkDir(p, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}

func (s *Storage) SoftDelete(rawPath, actor string) (TrashItem, error) {
	rel, full, err := s.resolvePath(rawPath)
	if err != nil || rel == "" {
		return TrashItem{}, ErrInvalidPath
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fi, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return TrashItem{}, ErrNotFound
		}
		return TrashItem{}, err
	}

	sz := fi.Size()
	if fi.IsDir() {
		sz = dirSize(full)
	}
	id := fmt.Sprintf("%d_%s", time.Now().UnixMilli(), randomHex(6))
	storedName := id + "_data"
	trashDir := filepath.Join(s.root, internalTrashDir)
	destPath := filepath.Join(trashDir, storedName)

	if err := os.Rename(full, destPath); err != nil {
		return TrashItem{}, err
	}

	item := TrashItem{
		ID:           id,
		Name:         path.Base(rel),
		OriginalPath: rel,
		StoredName:   storedName,
		IsDir:        fi.IsDir(),
		Size:         sz,
		DeletedAt:    time.Now().Unix(),
	}
	metaBytes, _ := json.Marshal(item)
	metaPath := filepath.Join(trashDir, id+".meta.json")
	if err := os.WriteFile(metaPath, metaBytes, 0o644); err != nil {
		return TrashItem{}, err
	}
	s.AppendAudit(actor, "trash", rel, "trashId="+id)
	return item, nil
}

func (s *Storage) HardDelete(rawPath, actor string) error {
	rel, full, err := s.resolvePath(rawPath)
	if err != nil || rel == "" {
		return ErrInvalidPath
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(full); os.IsNotExist(err) {
		return ErrNotFound
	}
	if err := os.RemoveAll(full); err != nil {
		return err
	}
	s.RevokeSharesForPath(rel)
	s.AppendAudit(actor, "hard_delete", rel, "")
	return nil
}

func (s *Storage) ListTrash() ([]TrashItem, error) {
	trashDir := filepath.Join(s.root, internalTrashDir)
	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return nil, err
	}
	items := make([]TrashItem, 0)
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".meta.json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(trashDir, de.Name()))
		if err != nil {
			continue
		}
		var item TrashItem
		if err := json.Unmarshal(b, &item); err != nil {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].DeletedAt > items[j].DeletedAt
	})
	return items, nil
}

func (s *Storage) RestoreTrash(trashID, rawTargetDir, actor string) (FileEntry, error) {
	id, err := validateName(trashID)
	if err != nil {
		return FileEntry{}, ErrInvalidPath
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	trashDir := filepath.Join(s.root, internalTrashDir)
	metaPath := filepath.Join(trashDir, id+".meta.json")
	b, err := os.ReadFile(metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			return FileEntry{}, ErrNotFound
		}
		return FileEntry{}, err
	}
	var item TrashItem
	if err := json.Unmarshal(b, &item); err != nil {
		return FileEntry{}, err
	}
	storedFull := filepath.Join(trashDir, item.StoredName)
	if _, err := os.Stat(storedFull); os.IsNotExist(err) {
		_ = os.Remove(metaPath)
		return FileEntry{}, ErrNotFound
	}

	targetDirRel := ""
	if strings.TrimSpace(rawTargetDir) != "" {
		targetDirRel, _, err = s.resolvePath(rawTargetDir)
		if err != nil {
			return FileEntry{}, err
		}
	} else {
		parent := path.Dir(item.OriginalPath)
		if parent != "." && parent != "/" {
			targetDirRel = parent
		}
	}

	_, targetDirFull, err := s.resolvePath(targetDirRel)
	if err != nil {
		return FileEntry{}, err
	}
	if err := os.MkdirAll(targetDirFull, 0o755); err != nil {
		return FileEntry{}, err
	}

	finalName, destFull := uniquePath(targetDirFull, item.Name)
	if err := os.Rename(storedFull, destFull); err != nil {
		return FileEntry{}, err
	}
	_ = os.Remove(metaPath)

	fi, err := os.Stat(destFull)
	if err != nil {
		return FileEntry{}, err
	}
	finalRel := finalName
	if targetDirRel != "" {
		finalRel = targetDirRel + "/" + finalName
	}
	m, pt := "", ""
	sz := int64(0)
	if !fi.IsDir() {
		m, pt = detectMimeAndPreview(finalName)
		sz = fi.Size()
	}
	s.AppendAudit(actor, "trash_restore", finalRel, "from="+id)
	return FileEntry{
		Name:        finalName,
		Path:        finalRel,
		IsDir:       fi.IsDir(),
		Size:        sz,
		ModTime:     fi.ModTime().Unix(),
		Mime:        m,
		PreviewType: pt,
	}, nil
}

func (s *Storage) PurgeTrash(trashID string, purgeAll bool, actor string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	trashDir := filepath.Join(s.root, internalTrashDir)
	if !purgeAll {
		id, err := validateName(trashID)
		if err != nil {
			return 0, ErrInvalidPath
		}
		metaPath := filepath.Join(trashDir, id+".meta.json")
		b, err := os.ReadFile(metaPath)
		if err != nil {
			if os.IsNotExist(err) {
				return 0, ErrNotFound
			}
			return 0, err
		}
		var item TrashItem
		_ = json.Unmarshal(b, &item)
		if item.StoredName != "" {
			_ = os.RemoveAll(filepath.Join(trashDir, item.StoredName))
		}
		_ = os.Remove(metaPath)
		s.AppendAudit(actor, "trash_purge", item.OriginalPath, "id="+id)
		return 1, nil
	}

	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, de := range entries {
		if strings.HasSuffix(de.Name(), ".meta.json") {
			count++
		}
		_ = os.RemoveAll(filepath.Join(trashDir, de.Name()))
	}
	s.AppendAudit(actor, "trash_purge_all", "", fmt.Sprintf("count=%d", count))
	return count, nil
}

func (s *Storage) PurgeExpiredTrash(retentionDays int) int {
	if retentionDays <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()
	items, err := s.ListTrash()
	if err != nil {
		return 0
	}
	purged := 0
	for _, it := range items {
		if it.DeletedAt > 0 && it.DeletedAt < cutoff {
			if n, err := s.PurgeTrash(it.ID, false, "system:gc"); err == nil {
				purged += n
			}
		}
	}
	return purged
}

func (s *Storage) OpenFile(rawPath string) (*os.File, os.FileInfo, string, error) {
	rel, full, err := s.resolvePath(rawPath)
	if err != nil || rel == "" {
		return nil, nil, "", ErrInvalidPath
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, "", ErrNotFound
		}
		return nil, nil, "", err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, "", err
	}
	if fi.IsDir() {
		_ = f.Close()
		return nil, nil, "", ErrInvalidPath
	}
	return f, fi, rel, nil
}

func (s *Storage) AppendAudit(actor, action, target, detail string) {
	s.auditMu.Lock()
	defer s.auditMu.Unlock()

	entry := AuditEntry{
		Time:   time.Now().Unix(),
		Actor:  actor,
		Action: action,
		Target: target,
		Detail: detail,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	logPath := filepath.Join(s.root, filepath.FromSlash(auditLogFilename))
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()

	// Compact occasionally if file grows past 2x auditMax lines
	s.compactAuditLocked(logPath)
}

func (s *Storage) compactAuditLocked(logPath string) {
	fi, err := os.Stat(logPath)
	if err != nil || fi.Size() < int64(s.auditMax*300) {
		return
	}
	f, err := os.Open(logPath)
	if err != nil {
		return
	}
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	_ = f.Close()
	if len(lines) <= s.auditMax {
		return
	}
	lines = lines[len(lines)-s.auditMax:]
	tmp := logPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err == nil {
		_ = os.Rename(tmp, logPath)
	}
}

func (s *Storage) ReadAudit(limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > s.auditMax {
		limit = 50
	}
	s.auditMu.Lock()
	defer s.auditMu.Unlock()

	logPath := filepath.Join(s.root, filepath.FromSlash(auditLogFilename))
	f, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return []AuditEntry{}, nil
		}
		return nil, err
	}
	defer f.Close()

	var all []AuditEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e AuditEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err == nil {
			all = append(all, e)
		}
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	// Return newest first
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all, nil
}
