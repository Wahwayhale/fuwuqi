package main

import (
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/homeserv/homeserv/internal/api"
	"github.com/homeserv/homeserv/internal/config"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/logger"
	"github.com/homeserv/homeserv/internal/resource"
	"github.com/homeserv/homeserv/internal/singleinstance"
	"github.com/homeserv/homeserv/internal/tray"
	"github.com/homeserv/homeserv/internal/winproc"
	"github.com/homeserv/homeserv/internal/wsl"
	ui "github.com/homeserv/homeserv/ui"
	webview "github.com/jchv/go-webview2"
)

func main() {
	// Lock main goroutine to the main OS thread - required for Windows GUI
	runtime.LockOSThread()

	// Single instance check
	if !singleinstance.CheckOrCreate("HomeServ") {
		fmt.Println("HomeServ is already running.")
		os.Exit(0)
	}

	cfg := config.Load()

	minimized := false
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--dev":
			cfg.DevMode = true
		case "--minimized":
			minimized = true
		case "--port":
			if i+1 < len(args) {
				port, err := strconv.Atoi(args[i+1])
				if err == nil && port >= 1 && port <= 65535 {
					cfg.APIPort = port
				}
				i++
			}
		}
	}

	if err := cfg.EnsureDirs(); err != nil {
		fmt.Fprintf(os.Stderr, "create directories failed: %v\n", err)
		os.Exit(1)
	}

	log, err := logger.New(cfg.LogDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logger failed: %v\n", err)
		os.Exit(1)
	}
	defer log.Close()

	log.Info("HomeServ starting...")
	if minimized {
		log.Info("Starting minimized to tray")
	}
	log.Info("Data directory: %s", cfg.DataDir)

	db, err := database.Open(cfg.DBPath)
	if err != nil {
		log.Error("open database failed: %v", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Migrate(); err != nil {
		log.Error("database migration failed: %v", err)
		os.Exit(1)
	}
	log.Info("Database migrated successfully")

	wslMgr := wsl.NewManager()
	srv, err := api.NewServer(db, wslMgr, cfg.DataDir)
	if err != nil {
		log.Error("init API server failed: %v", err)
		os.Exit(1)
	}

	// Start HTTP server immediately - don't block on WSL checks
	listenAddr := "127.0.0.1:0"
	if cfg.APIPort > 0 {
		listenAddr = fmt.Sprintf("127.0.0.1:%d", cfg.APIPort)
	}
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Error("listen failed: %v", err)
		os.Exit(1)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	log.Info("API server listening on 127.0.0.1:%d", port)

	mux := http.NewServeMux()
	mux.Handle("/api/", srv)

	distFS, err := fs.Sub(ui.DistFS, "dist")
	if err == nil {
		spaFS := &spaHandler{fs: http.FileServer(http.FS(distFS))}
		mux.Handle("/", spaFS)
		log.Info("Serving embedded UI")
	} else {
		uiDir := "ui/dist"
		if _, statErr := os.Stat(uiDir); statErr == nil {
			mux.Handle("/", http.FileServer(http.Dir(uiDir)))
			log.Info("Serving UI from %s", uiDir)
		}
	}

	httpServer := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	go func() {
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Error("server error: %v", err)
		}
	}()

	apiURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	log.Info("HomeServ is ready! %s", apiURL)

	// All slow background operations run AFTER the server starts,
	// so they never block window creation
	go func() {
		log.Info("WSL2 available: %v, dist exists: %v", wslMgr.IsAvailable(), wslMgr.DistExists())

		// Health checker
		healthChecker := resource.NewHealthChecker(wslMgr, db)
		healthChecker.Start(5 * time.Second)
		log.Info("Health checker started (5s scheduler interval)")

		srv.GetServiceLogManager().Start(2 * time.Second)
		log.Info("Persistent service log collector started (2s interval)")

		srv.GetCertificateManager().Start(15 * time.Minute)
		log.Info("Traefik certificate status synchronizer started (15m interval)")

		srv.GetDiskQuotaManager().Start(time.Minute)
		log.Info("Disk soft quota monitor started (1m interval)")

		// Recover services that were running before restart
		if err := srv.RecoverServices(); err != nil {
			log.Error("service route recovery failed: %v", err)
		} else {
			log.Info("Service recovery check completed")
		}

		// Start auto-backup scheduler
		if err := srv.GetBackupManager().StartAutoBackup(); err != nil {
			log.Error("start auto-backup scheduler failed: %v", err)
		} else {
			log.Info("Auto-backup scheduler started")
		}
	}()

	// Set up tray icon on the main thread
	t := tray.NewTray("HomeServ")
	t.AddItem("打开 HomeServ", func() {
		openBrowser(apiURL)
	})
	t.AddItem("退出", func() {
		t.Quit()
	})
	if err := t.Run(); err != nil {
		log.Error("tray init failed: %v", err)
	}

	if minimized {
		// Tray-only mode
		log.Info("Running in tray-only mode")
		t.RunMessageLoop()
	} else {
		// Window mode: create webview and run its message loop on the main thread.
		w := webview.New(cfg.DevMode)
		if w == nil {
			// WebView2 runtime not available - fall back to opening browser
			log.Error("WebView2 initialization failed, opening in browser instead")
			openBrowser(apiURL)
			t.RunMessageLoop()
		} else {
			w.SetTitle("HomeServ")
			w.SetSize(1200, 800, webview.HintNone)
			w.Navigate(apiURL)
			w.Run()
			w.Destroy()
			t.Quit()
		}
	}

	// Clean up tray icon and window
	t.Cleanup()

	log.Info("HomeServ stopped")
}

func openBrowser(url string) {
	cmd := exec.Command("cmd", "/c", "start", strings.ReplaceAll(url, "&", "^&"))
	winproc.Hide(cmd)
	_ = cmd.Start()
}

type spaHandler struct {
	fs http.Handler
}

func (h *spaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	api.SetSecurityHeaders(w.Header())
	path := r.URL.Path
	if path != "/" && !hasExt(path) {
		r.URL.Path = "/"
	}
	h.fs.ServeHTTP(w, r)
}

func hasExt(path string) bool {
	for _, ext := range []string{".html", ".js", ".css", ".map", ".ico", ".png", ".jpg", ".svg", ".woff", ".woff2", ".ttf"} {
		if len(path) >= len(ext) && path[len(path)-len(ext):] == ext {
			return true
		}
	}
	return false
}
