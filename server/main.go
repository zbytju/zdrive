package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const AppVersion = "1.1.0"

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Baseline anti-indexing & security headers on every response
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	p := r.URL.Path

	// Public drive route (strict prefix match)
	if p == s.cfg.PublicPrefix || strings.HasPrefix(p, s.cfg.PublicPrefix+"/") {
		s.handlePublic(w, r)
		return
	}

	// Direct-download share link route (strict /d/<token>, never exposes publicPrefix)
	if s.cfg.SharePrefix != "" && strings.HasPrefix(p, s.cfg.SharePrefix+"/") {
		s.handleDirectDownload(w, r)
		return
	}

	// Encrypted AI management channel (strict prefix match, only when configured)
	if s.admin != nil && strings.HasPrefix(p, s.cfg.AdminPath+"/") {
		s.admin.ServeHTTP(w, r)
		return
	}

	// Reject every other path uniformly without hints
	w.WriteHeader(http.StatusNotFound)
}

func runHealthcheck(cfg *Config) int {
	addr := cfg.ListenAddr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + cfg.PublicPrefix + "/api/health")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return 0
	}
	return 1
}

func main() {
	healthFlag := flag.Bool("healthcheck", false, "run local HTTP healthcheck and exit")
	versionFlag := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("zdrive %s\n", AppVersion)
		return
	}

	cfg, err := LoadConfig()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	if *healthFlag {
		os.Exit(runHealthcheck(cfg))
	}

	storage, err := NewStorage(cfg.DataDir, cfg.MaxUploadBytes, cfg.MaxQuotaBytes, cfg.AuditMaxEntries)
	if err != nil {
		log.Fatalf("storage init error: %v", err)
	}

	var adminHandler *AdminHandler
	if cfg.AdminPath != "" && len(cfg.AdminSecret) == 32 {
		adminHandler = NewAdminHandler(cfg, storage)
		log.Printf("encrypted AI management channel enabled on configured hidden path")
	} else {
		log.Printf("encrypted AI management channel disabled (set ADMIN_PATH and ADMIN_SECRET to enable)")
	}

	srv := &Server{
		cfg:     cfg,
		storage: storage,
		admin:   adminHandler,
	}

	stopGC := make(chan struct{})
	if cfg.TrashRetentionDays > 0 {
		go func() {
			ticker := time.NewTicker(6 * time.Hour)
			defer ticker.Stop()
			// Run one pass shortly after boot
			if n := storage.PurgeExpiredTrash(cfg.TrashRetentionDays); n > 0 {
				log.Printf("trash GC purged %d expired items", n)
			}
			for {
				select {
				case <-ticker.C:
					if n := storage.PurgeExpiredTrash(cfg.TrashRetentionDays); n > 0 {
						log.Printf("trash GC purged %d expired items", n)
					}
				case <-stopGC:
					return
				}
			}
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No tight ReadTimeout/WriteTimeout so large file streaming uploads/downloads on slow networks succeed
	}

	go func() {
		log.Printf("zdrive v%s listening on %s (public=%s, share=%s, quota=%dGB, maxUpload=%dMB)",
			AppVersion, cfg.ListenAddr, cfg.PublicPrefix, cfg.SharePrefix, cfg.MaxQuotaBytes/(1024*1024*1024), cfg.MaxUploadBytes/(1024*1024))
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server failed: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	fmt.Printf("received signal %s, shutting down...\n", sig)
	close(stopGC)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}
