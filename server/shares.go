package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const sharesFilename = ".meta/shares.json"

type ShareLink struct {
	Token     string `json:"token"`
	Path      string `json:"path"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	Downloads int64  `json:"downloads"`
}

func generateShareToken() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func isValidShareToken(token string) bool {
	if len(token) < 8 || len(token) > 64 {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (s *Storage) sharesFilePath() string {
	return filepath.Join(s.root, filepath.FromSlash(sharesFilename))
}

func (s *Storage) loadSharesLocked() map[string]*ShareLink {
	if s.shares != nil {
		return s.shares
	}
	s.shares = make(map[string]*ShareLink)
	raw, err := os.ReadFile(s.sharesFilePath())
	if err != nil {
		return s.shares
	}
	var list []*ShareLink
	if err := json.Unmarshal(raw, &list); err != nil {
		return s.shares
	}
	for _, it := range list {
		if it != nil && isValidShareToken(it.Token) && it.Path != "" {
			s.shares[it.Token] = it
		}
	}
	return s.shares
}

func (s *Storage) saveSharesLocked() error {
	shares := s.loadSharesLocked()
	list := make([]*ShareLink, 0, len(shares))
	for _, it := range shares {
		list = append(list, it)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt > list[j].CreatedAt
	})
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	dst := s.sharesFilePath()
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func (s *Storage) CreateOrGetShare(rawPath string, expiresInHours int, forceNew bool, actor string) (ShareLink, error) {
	rel, full, err := s.resolvePath(rawPath)
	if err != nil || rel == "" {
		return ShareLink{}, ErrInvalidPath
	}
	fi, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return ShareLink{}, ErrNotFound
		}
		return ShareLink{}, err
	}
	if fi.IsDir() {
		return ShareLink{}, ErrInvalidPath
	}

	now := time.Now().Unix()
	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	shares := s.loadSharesLocked()
	if !forceNew && expiresInHours <= 0 {
		for _, it := range shares {
			if it.Path == rel && (it.ExpiresAt == 0 || it.ExpiresAt > now) {
				return *it, nil
			}
		}
	}

	var expiresAt int64
	if expiresInHours > 0 {
		if expiresInHours > 24*365 {
			expiresInHours = 24 * 365
		}
		expiresAt = now + int64(expiresInHours)*3600
	}

	token := generateShareToken()
	for _, exists := shares[token]; exists; _, exists = shares[token] {
		token = generateShareToken()
	}

	link := &ShareLink{
		Token:     token,
		Path:      rel,
		CreatedAt: now,
		ExpiresAt: expiresAt,
		Downloads: 0,
	}
	shares[token] = link
	if err := s.saveSharesLocked(); err != nil {
		delete(shares, token)
		return ShareLink{}, err
	}
	s.AppendAudit(actor, "share_create", rel, "token="+token)
	return *link, nil
}

func (s *Storage) ListShares(filterPath string) ([]ShareLink, error) {
	var relFilter string
	if strings.TrimSpace(filterPath) != "" {
		var err error
		relFilter, err = cleanRelPath(filterPath)
		if err != nil {
			return nil, err
		}
	}

	now := time.Now().Unix()
	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	shares := s.loadSharesLocked()
	out := make([]ShareLink, 0)
	dirty := false
	for token, it := range shares {
		if it.ExpiresAt > 0 && it.ExpiresAt <= now {
			delete(shares, token)
			dirty = true
			continue
		}
		if relFilter != "" && it.Path != relFilter {
			continue
		}
		// Only return shares whose target file currently exists
		if _, full, err := s.resolvePath(it.Path); err == nil {
			if fi, statErr := os.Stat(full); statErr == nil && !fi.IsDir() {
				out = append(out, *it)
			}
		}
	}
	if dirty {
		_ = s.saveSharesLocked()
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out, nil
}

func (s *Storage) RevokeShare(token, actor string) error {
	token = strings.TrimSpace(token)
	if !isValidShareToken(token) {
		return ErrInvalidPath
	}

	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	shares := s.loadSharesLocked()
	it, ok := shares[token]
	if !ok {
		return ErrNotFound
	}
	target := it.Path
	delete(shares, token)
	if err := s.saveSharesLocked(); err != nil {
		return err
	}
	s.AppendAudit(actor, "share_revoke", target, "token="+token)
	return nil
}

func (s *Storage) ResolveShare(token string, countDownload bool) (*os.File, os.FileInfo, string, error) {
	token = strings.TrimSpace(token)
	if !isValidShareToken(token) {
		return nil, nil, "", ErrNotFound
	}

	now := time.Now().Unix()
	s.shareMu.Lock()
	shares := s.loadSharesLocked()
	it, ok := shares[token]
	if !ok {
		s.shareMu.Unlock()
		return nil, nil, "", ErrNotFound
	}
	if it.ExpiresAt > 0 && it.ExpiresAt <= now {
		delete(shares, token)
		_ = s.saveSharesLocked()
		s.shareMu.Unlock()
		return nil, nil, "", ErrNotFound
	}
	targetPath := it.Path
	s.shareMu.Unlock()

	f, fi, rel, err := s.OpenFile(targetPath)
	if err != nil {
		return nil, nil, "", ErrNotFound
	}

	if countDownload {
		s.shareMu.Lock()
		if cur, exists := s.loadSharesLocked()[token]; exists {
			cur.Downloads++
			_ = s.saveSharesLocked()
		}
		s.shareMu.Unlock()
	}

	return f, fi, rel, nil
}

func (s *Storage) UpdateSharePaths(oldRel, newRel string) {
	if oldRel == "" || newRel == "" || oldRel == newRel {
		return
	}
	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	shares := s.loadSharesLocked()
	prefix := oldRel + "/"
	changed := false
	for _, it := range shares {
		if it.Path == oldRel {
			it.Path = newRel
			changed = true
		} else if strings.HasPrefix(it.Path, prefix) {
			it.Path = newRel + strings.TrimPrefix(it.Path, oldRel)
			changed = true
		}
	}
	if changed {
		_ = s.saveSharesLocked()
	}
}

func (s *Storage) RevokeSharesForPath(rel string) {
	if rel == "" {
		return
	}
	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	shares := s.loadSharesLocked()
	prefix := rel + "/"
	changed := false
	for token, it := range shares {
		if it.Path == rel || strings.HasPrefix(it.Path, prefix) {
			delete(shares, token)
			changed = true
		}
	}
	if changed {
		_ = s.saveSharesLocked()
	}
}
