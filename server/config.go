package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	ListenAddr         string
	PublicPrefix       string
	SharePrefix        string
	AdminPath          string
	AdminSecret        []byte
	DataDir            string
	SiteTitle          string
	MaxUploadBytes     int64
	MaxQuotaBytes      int64
	TrashRetentionDays int
	AuditMaxEntries    int
}

func normalizePrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	s = strings.TrimRight(s, "/")
	if s == "" {
		return ""
	}
	return s
}

func envStr(key, fallback string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return v
}

func envInt64(key string, fallback int64) (int64, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s=%q: %w", key, v, err)
	}
	return n, nil
}

func LoadConfig() (*Config, error) {
	publicPrefix := normalizePrefix(envStr("PUBLIC_PREFIX", "/team-drive"))
	if publicPrefix == "" || publicPrefix == "/" {
		return nil, fmt.Errorf("PUBLIC_PREFIX must be a non-root path like /team-drive")
	}

	sharePrefix := normalizePrefix(envStr("SHARE_PREFIX", "/d"))
	if sharePrefix == "" || sharePrefix == "/" || sharePrefix == publicPrefix {
		return nil, fmt.Errorf("SHARE_PREFIX must be a valid non-root path distinct from PUBLIC_PREFIX")
	}

	adminPath := normalizePrefix(os.Getenv("ADMIN_PATH"))
	var adminSecret []byte
	if adminPath != "" {
		if adminPath == publicPrefix || strings.HasPrefix(adminPath, publicPrefix+"/") || strings.HasPrefix(publicPrefix, adminPath+"/") {
			return nil, fmt.Errorf("ADMIN_PATH (%q) must not overlap with PUBLIC_PREFIX (%q)", adminPath, publicPrefix)
		}
		rawSecret := strings.TrimSpace(os.Getenv("ADMIN_SECRET"))
		if rawSecret == "" {
			return nil, fmt.Errorf("ADMIN_SECRET is required when ADMIN_PATH is set")
		}
		decoded, err := hex.DecodeString(rawSecret)
		if err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("ADMIN_SECRET must be a 64-character hex string (32 bytes / 256-bit)")
		}
		adminSecret = decoded
	}

	maxUploadMB, err := envInt64("MAX_UPLOAD_MB", 500)
	if err != nil || maxUploadMB <= 0 {
		return nil, fmt.Errorf("MAX_UPLOAD_MB must be a positive integer")
	}

	maxQuotaGB, err := envInt64("MAX_QUOTA_GB", 20)
	if err != nil || maxQuotaGB <= 0 {
		return nil, fmt.Errorf("MAX_QUOTA_GB must be a positive integer")
	}

	trashDays, err := envInt64("TRASH_RETENTION_DAYS", 30)
	if err != nil || trashDays < 0 {
		return nil, fmt.Errorf("TRASH_RETENTION_DAYS must be >= 0")
	}

	auditMax, err := envInt64("AUDIT_MAX_ENTRIES", 500)
	if err != nil || auditMax < 10 {
		return nil, fmt.Errorf("AUDIT_MAX_ENTRIES must be >= 10")
	}

	return &Config{
		ListenAddr:         envStr("LISTEN_ADDR", ":8080"),
		PublicPrefix:       publicPrefix,
		SharePrefix:        sharePrefix,
		AdminPath:          adminPath,
		AdminSecret:        adminSecret,
		DataDir:            envStr("DATA_DIR", "/data"),
		SiteTitle:          envStr("SITE_TITLE", "小组共享网盘"),
		MaxUploadBytes:     maxUploadMB * 1024 * 1024,
		MaxQuotaBytes:      maxQuotaGB * 1024 * 1024 * 1024,
		TrashRetentionDays: int(trashDays),
		AuditMaxEntries:    int(auditMax),
	}, nil
}
